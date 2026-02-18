package function

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TODO: Replace with your actual Brevo API Key or loading from Secret Manager
const brevoAPIKey = "YOUR_BREVO_API_KEY"

// Use time.Time directly. Firestore handles the Timestamp conversion natively.
type EmailValidationData struct {
	Email   string    `json:"email" firestore:"email"`
	Date    time.Time `json:"date" firestore:"date"`
	Attends int       `json:"attends" firestore:"attends"`
	Code    int       `json:"code" firestore:"code"`
	Status  string    `json:"status" firestore:"status"`
}

type BrevoRequest struct {
	Sender          Sender           `json:"sender"`
	Subject         string           `json:"subject"`
	HTMLContent     string           `json:"htmlContent"`
	MessageVersions []MessageVersion `json:"messageVersions"`
}

type Sender struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type MessageVersion struct {
	To          []To   `json:"to"`
	HTMLContent string `json:"htmlContent"`
	Subject     string `json:"subject"`
}

type To struct {
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type BrevoResponse struct {
	MessageIDs []string `json:"messageIds"`
}

var (
	client         *firestore.Client
	clientOnce     sync.Once
	collectionName = "emailValidation"
)

// PrepareEmailValidation is the Cloud Function entry point
func PrepareEmailValidation(w http.ResponseWriter, r *http.Request) {
	// CORS handling
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Methods", "POST")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Safe, concurrent initialization
	clientOnce.Do(func() {
		ctx := context.Background()
		var err error
		client, err = firestore.NewClient(ctx, firestore.DetectProjectID)
		if err != nil {
			log.Fatalf("Failed to create client: %v", err)
		}
	})

	if strings.HasSuffix(r.URL.Path, "/validateCode") {
		handleValidateCode(w, r)
		return
	}
	handleCreateCode(w, r)
}

func handleCreateCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email == "" {
		respondJSON(w, http.StatusBadRequest, map[string]interface{}{"status": 400, "message": "Invalid request"})
		return
	}

	ctx := context.Background()
	docRef := client.Collection(collectionName).Doc(req.Email)
	doc, err := docRef.Get(ctx)

	var data EmailValidationData

	// Guard Clause: Handle DB error (excluding "not found")
	if err != nil && status.Code(err) != codes.NotFound {
		log.Printf("Firestore read error: %v", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"message": "Internal error"})
		return
	}
	
	// If document exists, populate data and run business rules
	if err == nil {
		doc.DataTo(&data)

		// Guard Clause: Max attempts
		if data.Attends >= 5 {
			respondJSON(w, http.StatusPaymentRequired, map[string]string{
				"message": "Too many attempts, please contact the administrator",
				"status":  "402",
			})
			return
		}

		// Guard Clause: Already valid and not expired
		if data.Status == "valid" && time.Now().Before(data.Date) {
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"status": data.Status,
				"message": "Code already validated",
			})
			return
		}

		// Re-validation required
		if data.Status == "valid" { // implicitly expired due to above check
			data.Status = "stand-by"
			data.Attends++
			data.Code = generateSecureCode()
			data.Date = time.Now().AddDate(1, 0, 0)
			
			updateFirestore(ctx, docRef, data)
			sendEmail(data.Email, data.Code)
			
			respondJSON(w, http.StatusOK, map[string]interface{}{
				"message": "Your account needs to be re-validated. Check your email.",
				"email":   data.Email,
				"status":  data.Status,
			})
			return
		}
		
		// Standard existing user attempt
		data.Attends++
	} else {
		// New User
		data = EmailValidationData{
			Email:   req.Email,
			Attends: 0,
		}
	}

	// Standard Generation (Happy Path)
	data.Code = generateSecureCode()
	data.Date = time.Now().AddDate(1, 0, 0)
	data.Status = "stand-by"

	updateFirestore(ctx, docRef, data)
	sendEmail(data.Email, data.Code)
	respondJSON(w, http.StatusOK, data)
}

func handleValidateCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
		Code  int    `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Email == "" || req.Code == 0 {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "400", "message": "Invalid request data"})
		return
	}

	ctx := context.Background()
	docRef := client.Collection(collectionName).Doc(req.Email)
	doc, err := docRef.Get(ctx)

	// Guard Clause: Not Found
	if status.Code(err) == codes.NotFound {
		respondJSON(w, http.StatusNotFound, map[string]string{"status": "404", "message": "Check your data"})
		return
	} else if err != nil {
		respondJSON(w, http.StatusInternalServerError, map[string]string{"message": "Internal error"})
		return
	}

	var data EmailValidationData
	doc.DataTo(&data)

	// Guard Clauses: Validation failures
	if data.Code != req.Code {
		respondJSON(w, http.StatusUnauthorized, map[string]string{"status": "401", "message": "Invalid code"})
		return
	}
	if data.Status == "valid" {
		respondJSON(w, http.StatusOK, map[string]string{"status": "200", "message": "code already valid"})
		return
	}
	if time.Now().After(data.Date) {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "400", "message": "Code expired"})
		return
	}

	// Happy Path: Success
	data.Status = "valid"
	updateFirestore(ctx, docRef, data)
	
	respondJSON(w, http.StatusOK, map[string]interface{}{
		"status": "success", "message": "Code verified", "data": data,
	})
}

// --- Helpers ---

// respondJSON centralizes the repetitive w.Header, w.WriteHeader, and json.Encode calls
func respondJSON(w http.ResponseWriter, statusCode int, payload interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	json.NewEncoder(w).Encode(payload)
}

// generateSecureCode uses crypto/rand instead of math/rand
func generateSecureCode() int {
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return int(n.Int64()) + 100000
}

func updateFirestore(ctx context.Context, docRef *firestore.DocumentRef, data EmailValidationData) {
	// Because we use Document IDs, Set() will Create if missing, or Update if existing.
	if _, err := docRef.Set(ctx, data); err != nil {
		log.Printf("Failed to update doc: %v", err)
	}
}

func sendEmail(email string, code int) {
	reqBody := BrevoRequest{
		Sender: Sender{
			Email: "no-reply@example.com",
			Name:  "My-App",
		},
		Subject:     "Code Access",
		HTMLContent: "<!DOCTYPE html><html><body><h1>Order Confirmation</h1><p>Thank you for your order.</p></body></html>",
		MessageVersions: []MessageVersion{
			{
				To: []To{
					{
						Email: email,
					},
				},
				HTMLContent: fmt.Sprintf("<!DOCTYPE html><html><body><h1>Access Code</h1><p>%d</p></body></html>", code),
				Subject:     "Verification Code",
			},
		},
	}

	jsonData, err := json.Marshal(reqBody)
	if err != nil {
		log.Printf("Error marshaling Brevo request: %v", err)
		return
	}

	req, err := http.NewRequest("POST", "https://api.brevo.com/v3/smtp/email", bytes.NewBuffer(jsonData))
	if err != nil {
		log.Printf("Error creating Brevo request: %v", err)
		return
	}

	req.Header.Set("accept", "application/json")
	req.Header.Set("api-key", brevoAPIKey)
	req.Header.Set("content-type", "application/json")

	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("Error sending email via Brevo: %v", err)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Printf("Error reading Brevo response: %v", err)
		return
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		log.Printf("Brevo API error: Status: %s, Body: %s", resp.Status, string(body))
		return
	}

	var brevoResp BrevoResponse
	if err := json.Unmarshal(body, &brevoResp); err != nil {
		log.Printf("Error unmarshaling Brevo response: %v, Body: %s", err, string(body))
		return
	}

	if len(brevoResp.MessageIDs) > 0 {
		log.Printf("Email sent successfully. Message IDs: %v", brevoResp.MessageIDs)
	} else {
		log.Printf("Email sent but no Message IDs returned. Response: %s", string(body))
	}
}

