# snap Spec

## Purpose

snap is a command-line tool that keeps compressed snapshots of a directory on local disk.

## Commands

- `snap create <dir>` must write a gzip-compressed tar archive of the directory into the archive directory, named with the UTC time of the snapshot.
- `snap list` must list the archives, newest first.
- `snap restore <archive> <dest>` must extract an archive into an empty destination directory and refuse a destination that is not empty.

## Behavior

- After each create, archives beyond the configured keep count must be pruned, oldest first.
- Every archive must have a SHA-256 checksum file written next to it, and restore must fail when the checksum does not match.
- snap works offline. It must not upload archives or contact any network service.
