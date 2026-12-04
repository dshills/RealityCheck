# Notes API Plan

## Phase 1 — Storage

1. Implement an in-memory Store with Create, Get, ListByOwner, Update, and Delete. Every method takes the owner and only touches that owner's notes.

## Phase 2 — HTTP

1. Add WithUser, which puts the authenticated user into the request context (the server's authentication layer calls it), and requireUser, middleware that rejects requests without one.
2. Implement the create, get, list, update, and delete handlers on Server.
3. Register the five routes behind requireUser in Server.Routes.
