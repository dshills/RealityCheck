# Notes API Spec

## Purpose

An HTTP JSON API where each signed-in user keeps private text notes.

## Requirements

- POST /notes must create a note owned by the caller and return it.
- GET /notes/{id} must return one of the caller's notes.
- GET /notes must list the caller's notes.
- PUT /notes/{id} must replace the text of one of the caller's notes.
- DELETE /notes/{id} must delete one of the caller's notes.
- Every endpoint must require an authenticated user. There are no anonymous endpoints.
- Notes are private. A user can only read or change their own notes, and notes cannot be shared with other users.
- Notes are stored in memory.

## Out of scope

- Searching notes, attachments, and exporting notes are not part of this service.
