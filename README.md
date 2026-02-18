# Go Email Validation Cloud Function

This project contains a Google Cloud Function written in **Go** that handles email validation users. It generates secure verification codes, stores them in **Firestore**, sends them via **Brevo** (formerly Sendinblue), and validates the codes submitted by users.

## Features

- **Generate Verification Code**: Creates a secure user verification code.
- **Store in Firestore**: Saves the code, creation date, and status in a Firestore collection.
- **Send Email**: Uses the **Brevo API** to send the verification code to the user's email address.
- **Validate Code**: Verifies the code submitted by the user.
- **Rate Limiting**: Includes logic to limit the number of attempts per email.

## Prerequisites

- **Google Cloud Platform (GCP) Project** with Cloud Functions and Firestore enabled.
- **Firestore Database** created.
- **Brevo Account** with an active API Key.

## Configuration

The function uses the following configuration (currently set as constants in the code):

- **Brevo API Key**: Your Secret API Key from Brevo.
- **Collection Name**: The name of the Firestore collection to store validation data.

## Deployment

Deploy the function to Google Cloud using the `gcloud` command-line tool.

```bash
gcloud functions deploy PrepareEmailValidation \
  --runtime go125 \
  --trigger-http \
  --allow-unauthenticated \
  --region <YOUR_REGION> \
  --project <YOUR_PROJECT_ID>
```

## API Usage

### 1. Request Verification Code

**Endpoint**: `/` (Root path)  
**Method**: `POST`

**Request Body**:

```json
{
  "email": "user@example.com"
}
```

**Response (Success)**:

```json
{
  "email": "user@example.com",
  "date": "2024-01-01T12:00:00Z",
  "attends": 1,
  "code": 123456,
  "status": "stand-by"
}
```

### 2. Validate Code

**Endpoint**: `/validateCode`  
**Method**: `POST`

**Request Body**:

```json
{
  "email": "user@example.com",
  "code": 123456
}
```

**Response (Success)**:

```json
{
  "status": "success",
  "message": "Code verified",
  "data": {
    "email": "user@example.com",
    "status": "valid",
    ...
  }
}
```

