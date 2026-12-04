# snap Plan

## Phase 1 — Archives

1. Implement Create, which tars and gzips a directory into a timestamped archive.
2. Implement List and Restore. Restore checks that the destination is empty.

## Phase 2 — Integrity and retention

1. Write a SHA-256 checksum file with WriteChecksum after each create, and check it with VerifyChecksum before each restore.
2. Implement Prune, which keeps the newest archives up to the keep count.

## Phase 3 — CLI

1. Implement main and run, and one function per command: cmdCreate, cmdList, and cmdRestore.
