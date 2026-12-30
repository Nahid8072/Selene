# ADR-002 — Go-owned Git Smart HTTP v1 transport

- Status: Accepted
- Date: 2026-11-19
- Acceptance date: 2026-11-19

D1–D44 are unchanged. This ADR records supplements. It does not rewrite or renumber those decisions.

## Decision

Selene’s synchronization worker is the network transport for Git protocol version 1 over Smart HTTP.

1. Go issues the HTTPS requests, handles redirects, resolves DNS, and dials.
2. Automatic redirect following is disabled. The client uses HTTP/1.1 and does not reuse connections.
3. Discovery and upload-pack requests send `Git-Protocol: version=1`.
4. The URL hostname is the TLS SNI and the certificate-verification name. A public IP URL uses that IP as the verification name. The system trust store is used. Certificate verification stays enabled. No private CA is created.
5. Git runs only local commands: `init`, `index-pack`, `update-ref`, `rev-parse`, `rev-list`, `cat-file`, and, in tests, `check-ref-format`. The bare repository has no network remote.
6. Pack bytes are accepted only through one argument array whose keep element is exactly `--keep=selene-sync-<canonical-operation-uuid>`.
7. Refs change only after `index-pack` exits 0 and `git cat-file -t` reports `commit` for the advertised default-branch object, and only inside one `git update-ref --stdin -z` transaction.
8. The registered `remote_url` is not rewritten when a server redirects.

Push, `git-receive-pack`, protocol v0, protocol v2, dumb HTTP, shallow or partial clone, a private CA, and a TLS-intercepting proxy are outside this decision.

## Protocol version

Version 0 is the original wire protocol. Version 1 is that protocol plus a version string in the server’s initial response. Version 2 is the separate version-2 protocol. Git’s own client falls back to version 0 when a server does not support the requested version. Selene does not.

On the Ubuntu Git 2.43.0 build, `git http-backend` given `GIT_PROTOCOL=version=1` returned a service pkt-line, a flush, `000eversion 1\n`, the ref list or the empty-list line, and a final flush. Without `GIT_PROTOCOL`, the version line was absent. A version-2 body began with `000eversion 2\n` and had no `# service=git-upload-pack` line.

Selene sends `Git-Protocol: version=1` on discovery and on upload-pack. After the service pkt-line and its flush, the next pkt-line must be `version 1` with an optional trailing LF. Any other version line fails the sync with `upstream_unavailable`. No POST is sent and no pack is indexed. A version-2 result body is rejected. A server that ignores `Git-Protocol` is speaking version 0 and is rejected.

## D25 protocol-target supplement

This supplements D25. It does not reorder D25’s eight steps. Registration continues to use production URL checking only. Step 7 still maps any query on a repository base to `invalid_remote_url`. The protocol-target rule is never applied to the stored URL.

The stored base is rechecked with production D25 before a suffix is added. Discovery is that base plus the segments `info` and `refs`, joined with one slash, and the raw query exactly `service=git-upload-pack`. The upload-pack URL is the base plus the segment `git-upload-pack`, with an empty query. Neither request carries a fragment. A trailing slash on the stored path is not written back.

Suffix split, after a URL is absolute and dot-segments are removed:

- Final segments `info` and `refs`: discovery suffix. Removed before D25. The query is withheld from D25.
- Final segment `git-upload-pack`: RPC suffix. Removed before D25. The query is withheld from D25.
- Any other path: the whole URL is the base, so a query reaches D25 step 7.

The split is by path segment. The stored URL is never suffix-split. A redirect is resolved against the current request URL, then split and validated.

| Shape | Rule |
| --- | --- |
| Relative path | Resolve against the current request URL, then split and validate. |
| Scheme-relative `//host/...` | Keep `https`, then split and validate. |
| Absolute | Replace the target, then split and validate. |
| Same host and port, different path | One hop. D25 on the new base. DNS again. |
| Different host | One hop. D25, DNS, a new dial, and a new TLS handshake. SNI is the new hostname. |
| Different port | One hop. The non-443 port stays on the base. The previous connection is not reused. |
| HTTPS to HTTP | `unsupported_scheme`. No dial. |
| Query on a base, or a discovery query other than the exact parameter | `invalid_remote_url`. No dial. |
| Return to an earlier host | D25 and DNS again. An earlier acceptance is not an allow-list. |

The discovery query is valid only when its raw value is exactly `service=git-upload-pack`. An empty parameter, a duplicate key, a second key, `service=git-receive-pack`, a leading or trailing `&`, a `;`, and a percent-encoded lookalike are `invalid_remote_url` and are not dialed. Any query on the POST URL is `invalid_remote_url` and is not dialed.

## D29 transport clarification

D29 says the actual Git connection must be pinned to validated addresses while retaining TLS verification, SNI, and hostname, or an equivalent controlled proxy policy.

Selene’s Go client is that outbound boundary. Each dial uses an address from the hop’s accepted set. SNI and hostname verification use the URL hostname. The certificate checked is the origin certificate, using the system trust store. Git stores objects and refs locally and does not open the origin connection. The pin, the fresh resolution, and the certificate checks stay. No private CA is added. This clarification does not replace the D29 sentence in `DECISIONS.md`.

## D28 redirect counter

One counter covers the sync operation. Discovery `GET` and upload-pack `POST` share it. It starts at zero and is not reset between them.

A response of `301`, `302`, `303`, `307`, or `308` consumes one count before its `Location` is interpreted. Count six is `redirect_limit_exceeded`. That `Location` is not read and not dialed. A sixth discovery hop sends no POST.

Counts one through five are validated before a dial. `GET` may follow `301`, `302`, `303`, `307`, and `308`. `POST` may follow `307` and `308`. A `POST` of `301`, `302`, or `303` consumes a count, is validated, and is not followed. The sync then fails with `upstream_unavailable`. Any other `3xx`, including `304`, is not followed and does not consume a permitted hop. A counted status within budget without exactly one `Location` is `invalid_remote_url`. The HTTP client does not follow redirects itself.

## Connection confinement

HTTP/1.1 only. HTTP/2 is disabled. Keep-alives are disabled, so every request uses a new connection. For every request, including every followed redirect, DNS or the literal-address check runs again under D35 and D38 immediately before the dial. The deadline is a child of the sync context and at most five seconds. An earlier parent deadline wins. A cancelled or expired context fails even when addresses were returned. Any prohibited address, including a mixed answer, is `remote_address_rejected` and is not dialed. NXDOMAIN or an empty non-temporary answer is `remote_unresolvable`. Timeout, cancellation, a temporary error, a nil resolver, or an unproven result is `dns_resolution_failed`. IP literals skip DNS and still pass the prohibited-address check. There is no retry, no cache, and no lookup inside the dialer.

The dialer connects only to an address in that hop’s accepted set. A request to dial any other address fails closed. TLS uses the system roots, with verification enabled. SNI is that hop’s URL hostname. Automatic compression is disabled and the client sends no `Accept-Encoding`. The transport does not consult `HTTP_PROXY`, `HTTPS_PROXY`, or `NO_PROXY`. No `Authorization` header, credential helper, or `.netrc` entry is used.

## HTTP validation

Discovery sends `Git-Protocol: version=1`, `Accept: application/x-git-upload-pack-advertisement`, `Cache-Control: no-cache`, and `Pragma: no-cache`. It sends no `Accept-Encoding`, `If-None-Match`, or `If-Modified-Since`.

Upload-pack sends `Content-Type: application/x-git-upload-pack-request`, `Accept: application/x-git-upload-pack-result`, `Git-Protocol: version=1`, `Cache-Control: no-cache`, and `Pragma: no-cache`, and no `Accept-Encoding`.

Discovery is accepted only as HTTP 200 with media type exactly `application/x-git-upload-pack-advertisement` and no parameters. The upload-pack result is accepted only as HTTP 200 with media type exactly `application/x-git-upload-pack-result` and no parameters. A `304`, another media type, or a `Content-Encoding` other than a single `identity` fails the sync before the body is parsed. The discovery body is not cached. Body caps apply to the bytes on the wire.

## Stateless upload-pack framing

The interactive pack protocol ends the want phase with a flush and then uses a later exchange for haves. The Smart HTTP text writes one `compute_request` as a want list, a have list, and a `request_end` of either `0000` or `done`. Its example is want lines, have lines, then `0000`.

Those descriptions were tested separately against Git 2.43.0 `/usr/bin/git`, `/usr/lib/git-core/git-remote-http`, and `git http-backend`, with `Git-Protocol: version=1`.

`git -c protocol.version=1 clone` executed `git-remote-http`. The POST body for a mirror with no local objects was want, `0000`, `0009done\n`, and nothing after `done`. A later fetch sent want, `0000`, have lines, and `0009done\n`.

Direct POSTs to `git http-backend` showed:

| Body | Result |
| --- | --- |
| `want`, flush, `done` | HTTP 200, `application/x-git-upload-pack-result`, and a pack |
| `want`, flush, `have`, `done` | HTTP 200 and a pack |
| `want`, `have`, flush | `protocol error, expected to get object ID, not 'have'` |
| `want`, `done` | `protocol error, expected to get object ID, not 'done'` |
| `want`, flush, `have`, flush | an acknowledgement and no pack |

A capability list of `side-band-64k ofs-delta thin-pack no-progress agent=selene`, without `multi_ack_detailed` or `include-tag`, still produced a pack for both shapes. One POST is sufficient. A result that contains no pack fails the sync.

Selene’s upload-pack body is:

```text
PKT-LINE("want" SP <object-id> SP <capability-list> LF)
*PKT-LINE("want" SP <object-id> LF)
flush-pkt
*PKT-LINE("have" SP <object-id> LF)
PKT-LINE("done" LF)
```

`PKT-LINE("done" LF)` is `0009done\n`. The flush is `0000`. An initial sync has no have lines. Consecutive want lines have no flush between them. Consecutive have lines have no flush between them. There is no flush after `done`. The flush is inside this one POST. It is the byte this `upload-pack` requires before a `have` or `done`. It is not a second HTTP request.

## Capability negotiation

- `side-band-64k` if advertised, otherwise `side-band` if advertised. Never both. If neither is advertised, the result is a raw pack and neither name is sent.
- `no-progress` only together with the one side-band capability being requested. It is not a server-advertised capability. It is omitted when no side-band mode is requested. Stream 3 is fatal. Stream 2 is discarded and not logged.
- `thin-pack` only if advertised.
- `ofs-delta` only if advertised.
- `object-format=<negotiated>` only if the server advertised `object-format`, and only for `sha1` or `sha256`.
- `agent=selene` only if the server advertised `agent`.

`include-tag` is not sent. Each selected `refs/tags/*` id is already its own want. These names are not sent: `include-tag`, `multi_ack`, `multi_ack_detailed`, `no-done`, `filter`, `deepen`, `deepen-since`, `deepen-not`, `deepen-relative`, and `shallow`.

Wants are the advertised `refs/heads/*` and `refs/tags/*` ids that pass validation. Haves are commits from `git rev-list --all`, oldest omitted first when the have cap applies. An empty mirror sends no haves. Omitting a have is safe. Sending an id the mirror does not contain fails the sync.

## Discovery, HEAD, and the empty repository

A discovery body is the service line, a flush, `version 1`, the ref list or the empty-list line, and a final flush. The first ref line may carry capabilities after a NUL, including when that ref is `HEAD`. `symref=HEAD:...` does not change the stored `default_branch`.

`git check-ref-format HEAD` fails without `--allow-onelevel`. Exact `HEAD` is taken out before the normal ref rules. At most one `HEAD` line is allowed. Its id must be lowercase hexadecimal of the negotiated width and must not be the zero id. `HEAD` is not written. `HEAD^{}` is rejected. `head`, `HEAD/foo`, and `refs/HEAD` are not this pseudoref. The configured branch must still appear as exact `refs/heads/<default_branch>`.

A pkt-line data component is at most 65516 bytes, and the whole line is at most 65520 bytes. A bad length or a short stream is malformed and is `upstream_unavailable`.

Absent `object-format` means SHA-1. The only explicit values are `sha1` and `sha256`. A later advertisement whose format differs from the mirror fails before the POST.

A valid empty version-1 advertisement is the service line, a flush, `version 1`, one line of `<zero-id> SP capabilities^{} NUL <capability-list>`, and a flush. The zero-id width matches the format. That line is not a ref and not `HEAD`. A valid empty advertisement has no default branch, so the missing-branch path applies. No empty repository receives a pin.

## Default branch and ref updates

The default-branch check happens after discovery and before the POST, `git init`, `index-pack`, and any ref transaction. The advertised id is recorded. A local ref is not evidence.

After `index-pack` exits 0, and before `update-ref`, `git cat-file -t` on that id must report `commit`. Otherwise there is no ref transaction, the operation’s `.keep` file is removed, and the database pin stays unchanged.

Before the forward transaction, every ref that will be written is recorded. A ref that already exists contributes its current object id. A ref that does not exist is marked created.

The forward transaction is one `git update-ref --stdin -z` session: `start`, one `update` or `create` per selected ref, `prepare`, `commit`, with `--no-deref`. An existing ref is updated to the advertised id with the saved id as the guard. A missing ref is created at the advertised id. Refs the remote no longer advertises are left in place. This decision does not prune. A failed `prepare` leaves the previous refs unchanged, and a session that ends without `commit` aborts.

After `commit`, `git rev-parse` of `refs/heads/<default_branch>` must return the advertised id, and `git cat-file -t` must report `commit`. Only then may the success transaction set `cached_commit` and `last_synced_at`.

If that read-back fails, one compensating `git update-ref --stdin -z` transaction undoes every ref in the forward batch:

- A ref that existed is updated back to its saved object id. The guard is the object id the forward transaction installed.
- A ref the forward transaction created is deleted. The guard is the installed object id.

`start`, those commands, `prepare`, and `commit` are one session. On Git 2.43.0, that mixed transaction restored an existing branch and deleted a newly created branch. A guard that did not match failed `prepare`, and both refs stayed at the post-update values. A failed compensation does not continue as a second, partial transaction. The database pin does not move. The `.keep` file is removed. The repository is not left `ready`.

A first sync whose default branch is absent fails before `git init`. The repository and cache become `error`, and `cached_commit` stays null, with `upstream_unavailable`. A later sync becomes `degraded` and keeps the previous pin. This decision does not add an error code.

The ref transaction makes its own batch succeed or abort together. It does not freeze a snapshot for every concurrent reader of the ref files. From the start transaction until success or failure, the repository is `syncing` and the cache entry is `warming`. A consumer may treat the mirror as ready only when the status is `ready` and the commit is the stored `cached_commit`.

## Ref validation

`git check-ref-format --stdin` is not available on Git 2.43.0. Sync does not spawn one Git process per advertised name.

Exact `HEAD` is handled first. Every other name is checked by a Go implementation of the ten rules in the installed `git-check-ref-format` manual, without `--allow-onelevel`, `--normalize`, or `--branch`. A parity test compares that function with `git check-ref-format` on a corpus. The same pass rejects a duplicate name, a directory/file conflict, a bad object id, a bad peel, and a name containing NUL, LF, or CR.

Only passing `refs/heads/*` and `refs/tags/*` names are written. After `index-pack`, and before `update-ref`, each peel id must equal `git rev-parse --verify <object-id>^{}`.

## Pack retention

The keep argument is one argv element, `--keep=selene-sync-<canonical-operation-uuid>`. Git writes that message plus LF. Recovery matches the exact message plus LF. Removing the file does not delete the pack object.

The `.keep` file is deleted after a matching read-back and before the database success transaction. It is also deleted when the default-branch object is not a commit, peel verification fails, the ref transaction fails, or compensation runs. A failed `index-pack` deletes a `tmp_pack_*` file in that mirror and does not delete `pack-<id>.pack`, `.idx`, or `.rev`. Startup recovery deletes Selene `.keep` files for operations this process is not running, and stale `tmp_pack_*` files in a mirror being reconciled. It does not delete pack files, loose objects, or refs, and it does not run `git gc` or `git prune`.

## Object count

`object_count` is the number of distinct Git objects in the mirror’s own object database. It is not a commit count and it is not `disk_bytes`. `git rev-list --count` is not this field. The command is:

```text
git cat-file --batch-check --batch-all-objects --unordered --buffer
```

`object_count` is the number of non-empty lines when that command exits 0. If `objects/info/alternates` exists, the count is not taken. A non-zero exit or a truncated stream stores null and source `unavailable`. A real zero from a successful empty listing may be stored. Zero is not a substitute for a failed command. `disk_bytes` is a completed walk of the mirror directory.

## Accepted initial defaults

These values are accepted initial defaults for Milestone 5. They are not a renumbering of D1–D44. An implementation does not substitute different silent numbers.

| Bound | Accepted initial default |
| --- | --- |
| Discovery response body | 32 MiB |
| Advertised refs, excluding one empty-list line and one `HEAD` | 100,000 |
| `have` lines | 16,384 |
| Upload-pack request body | 32 MiB |
| Upload-pack response body, and bytes passed to `index-pack` | 8 GiB |
| Response header block, including the status line | 64 KiB |
| Response header fields | 64 |
| One response header value | 8 KiB |
| TCP connect and TLS handshake | 30 seconds |
| Time to first response byte, and idle gap between body bytes | 60 seconds |
| Network phase of one sync, after the start transaction | 15 minutes |
| DNS resolution | 5 seconds, the existing D38 budget |
| One pkt-line | 65,520 bytes |

If haves would exceed the have count or the request-body bound, the oldest haves are omitted. If wants alone exceed the body bound, or another bound is exceeded, the sync fails with `upstream_unavailable` and the pin stays unchanged. A transfer timeout fails with `git_timeout`.

## Database behavior

Accepted operation, repository, and cache transitions stay as they are. This ADR adds no workspace or benchmark behavior, no schema change, and no change to the three-row registration transaction.

A session advisory lock for the repository is taken on a dedicated connection before the start transaction. Its class is not migration lock `160001`. It is held until the success or failure transaction commits. A second sync returns `202` with the in-flight operation id. `needs_reconciliation` returns `409` `sync_in_progress`.

The start transaction sets `syncing`, `warming`, operation `running`, and `cache_warm_started`, and commits before any origin dial. The HTTP handler returns `202` after that commit. A stored URL that fails D25 before the start transaction returns that code and writes nothing.

The mirror directory is created only after discovery contains the version line and the exact default branch. `git init --bare` uses an empty template, an empty `core.hooksPath`, the detected object format, and umask `027`.

The success transaction is the only writer of `cached_commit` and `last_synced_at`. The failure transaction leaves the pin and `last_synced_at` unchanged. A first failure with no pin sets `error`. A later failure sets `degraded`.

Startup recovery runs before new mutations. An `accepted`, `running`, or `needs_reconciliation` refresh becomes `failed` with `interrupted`. Recovery does not mark the repository `ready` and does not move the pin.

## Guarantees

- A query on the registered URL fails D25 before DNS. The only dialed query is `service=git-upload-pack`.
- Five redirects may be followed. The sixth is not dialed. Each followed hop resolves again and dials only an address in that hop’s accepted set, on a new HTTP/1.1 connection, with SNI set to that hostname.
- HTTPS to HTTP, a prohibited address, and a mixed DNS answer are not dialed. An untrusted certificate fails before `index-pack`.
- Discovery requires the version-1 line. Version 0 and version 2 are not used as fallbacks.
- The upload-pack POST is one body: want lines, one flush, have lines, `done`.
- Exact `HEAD` may appear once and is not written. The default branch must still be advertised. `cat-file -t` must report `commit` before any ref update, and the read-back must equal the advertised id before the pin moves.
- A failed read-back runs one compensating transaction. The pin does not move and the repository is not reported `ready`, including when compensation fails.
- `object_count`, when numeric, is the `cat-file --batch-all-objects` line count.
- `.keep` removal does not delete pack objects required by the committed pin or a lease.
