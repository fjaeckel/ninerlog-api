# Terms and privacy policy

An installation can publish its own terms of service, its own privacy policy, both, or neither.
What it publishes has to be accepted before the logbook can be used, and every later version is
shown to its pilots as a list of changes.

Nothing is published by default. NinerLog ships no texts: whoever runs the server is responsible
for the data in it, so whoever runs the server writes the documents.

## Publishing documents

Set `LEGAL_DOCS_PATH` to a folder of this shape and restart the API:

```
legal/
  terms/
    2027-01-31.en.md
    2027-01-31.de.md
  privacy/
    2027-01-31.en.md
    2027-01-31.de.md
    2027-06-01.en.md
    2027-06-01.de.md
```

- The folder names are fixed: `terms` and `privacy`. Leave one out to publish only the other.
- The file name is the version and the language. The version is a date and the document takes
  effect at 00:00 UTC on that date. A file dated in the future is not served until then.
- The text is Markdown and starts with a `# Title`.
- A version may exist in one language only. A reader is given their language, else English, else
  whatever exists.
- **Keep every old version.** The changes shown to a pilot are computed between the version they
  accepted and the current one. When the accepted version is gone, they are shown the full text.
- Never edit a published version. Add a file with a new date.
- Leave numbers out of headings. Inserting a section would otherwise show every later heading as
  changed.

A misnamed or empty file, or a folder that does not exist, stops the API at startup. An existing
folder without documents is the same as an unset variable.

`GET /admin/config` lists the versions in effect as `legalDocuments`, and
`legalAcceptancePending` counts the accounts that have not accepted all of them.

## What a pilot sees

| Situation | Result |
| --- | --- |
| New account | `POST /auth/register` needs `acceptedDocuments` naming every current version, else `403` `legal_acceptance_required` |
| Existing account, first document published | Asked to accept after signing in, or on the next request when already signed in |
| New version | Asked again, with the changes since the version they accepted |
| Single sign-on account | Provisioned by the provider, asked on the first request |

Until everything is accepted, authenticated requests answer `403` with
`code: legal_acceptance_required`. The session stays valid; see
[SESSION_CONTRACT.md](./SESSION_CONTRACT.md#5-what-each-failure-means-to-a-client).

These stay open without acceptance, so that nobody has to agree to anything to take their data
and leave:

- everything under `/auth/`
- `GET` and `POST /users/me/legal`
- `GET` and `DELETE /users/me`
- `GET` and `DELETE /users/me/data`
- `GET /exports/*`
- `GET /licenses`, `GET /credentials` and the `GET` operations on their attached files, because
  files are not part of any export

## Endpoints

| Endpoint | Access | Purpose |
| --- | --- | --- |
| `GET /legal` | Public | Current versions, and the retention periods this server enforces |
| `GET /legal/{documentType}` | Public | One document as Markdown, with the list of versions so far |
| `GET /legal/{documentType}/changes` | Public | What changed between two versions, paragraph by paragraph and word by word |
| `GET /users/me/legal` | Signed in | What the account has accepted, and whether anything is missing |
| `POST /users/me/legal` | Signed in | Accept current versions; a superseded one answers `409` `legal_version_outdated` |

## What is recorded

`legal_acceptances` holds the account, the document, its version and the time. No IP address and
no user agent is stored. The rows are deleted with the account. They are not part of the data
export: an acceptance belongs to one installation and is not carried over to another.

## Rolling out a new version

1. Deploy API and clients that know about acceptance before the first document is published. An
   older client shows the server's message, which sends the pilot to a web browser; accepting
   there unblocks every client.
2. Add the new files with the date they should take effect, and keep the old ones.
3. Restart the API ahead of that date. The switch happens at 00:00 UTC without another restart.

## Implementation

- `internal/legal`: loads the folder and compares versions. Paragraphs, list items and table rows
  are aligned first, then compared word by word.
- `internal/service/legal.go`: current versions, acceptance, status. A complete acceptance is
  cached in memory per user, so the check costs no query on the requests that follow.
- `internal/api/middleware/legal.go`: the check itself, after authentication and rate limiting.
