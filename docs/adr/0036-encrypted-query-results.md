# 0036. Encrypted query results

- Status: Accepted
- Date: 2026-12-30
- Issues: #1559

## Context

A statement's rows are stored as an Arrow file in object storage, so that they can
be paged, sorted and exported after the run. Baleia decides who may read them, but
whoever reads the bucket, a replica of it or a backup needs no permission from
Baleia. The files were stored in the clear and never deleted.

Results are written as a stream of unknown length, up to `BALEIA_RESULT_MAX_BYTES`,
and read at random offsets: the Arrow file reader reads the footer, then the
batches of a page.

## Decision

1. The worker encrypts a result before it uploads it (`internal/resultstore`).
   Each object has a random 256-bit data key of its own.
2. The format is AES-256-GCM over 64 KiB blocks, the STREAM construction: the
   nonce is the block index and a final-block flag, and the additional data is the
   header and the object key. Exactly one block is final. The package comment is
   the specification.
3. The data key is sealed by a keyring derived from `BALEIA_ENCRYPTION_KEY` with
   its own info string (`baleia/results/v1`), bound to the object key, and kept in
   `query_result_keys`. It is never written to the bucket.
4. `query_result_keys` has no foreign key to the query history and nothing in the
   history references it, so no sealed key reaches a cold copy of the history
   ([ADR 0024](0024-cold-storage-and-retention.md)).
5. The name of an object says how it is read. A name ending in `.enc` is never
   served as stored. Only the two layouts used before encryption are.
6. The API and the worker do not start without `BALEIA_ENCRYPTION_KEY`.
7. `BALEIA_RESULT_RETENTION` (default `7d`) bounds how long a result is kept. A
   daily pass deletes the data keys first and then the objects, by age, under
   `query-results/` only. The storage client refuses to delete anything else.

## Consequences

What a reader of each place gets:

| Who holds | Gets |
|---|---|
| The bucket, a replica or a backup of it | Ciphertext, object names (execution, statement, a random part), sizes and dates |
| The bucket and Baleia's database | The same: the data keys are sealed |
| The bucket, the database and `BALEIA_ENCRYPTION_KEY` | Every result whose key row they have |

- Deleting a key row makes its object unreadable wherever copies of it are,
  including noncurrent versions of a versioned bucket. A backup of the database
  still holds the sealed key until that backup expires.
- The objects stored before encryption are in the clear until retention deletes
  them. On a versioned bucket only a lifecycle rule removes their old versions.
- The cold copies of the query history are not encrypted by this decision: they
  hold the SQL text, not rows.
- Anything that reads a result goes through `internal/resultstore`. A reader of the
  object itself gets ciphertext.
- Losing `BALEIA_ENCRYPTION_KEY` loses the stored results. A rotation re-seals the
  data keys; the objects are not rewritten.
- A result adds one row to the database, deleted with it.

## Current compliance

The worker's result sink, both HTTP result endpoints and the MCP tools go through
`internal/resultstore`; `internal/arch_test.go` fails if another package reaches
the stored objects. Two gaps remain:

- The retention floor is checked against `BALEIA_EXECUTION_TIMEOUT`. A workload
  class runtime bound, set in the database, replaces that timeout and is not
  checked: one longer than the retention would let a running script lose results.
- A download that meets damage after it started is cut off rather than answered
  with an error: the status is already sent.

## Alternatives considered

- **Server-side encryption of the bucket.** The store decrypts for anyone who may
  read the object, so it does not protect against a reader of the bucket, and not
  every S3-compatible store offers it.
- **One key for every result, or one derived from the object key.** Deleting a
  result's key would not be possible, and a single key would seal too many blocks.
- **The sealed key in the object's metadata or header.** A copy of the bucket
  would carry everything but the master key, and retention could not make copies
  unreadable.
- **A whole-object AEAD.** It needs the whole result in memory and cannot be read
  at an offset.
