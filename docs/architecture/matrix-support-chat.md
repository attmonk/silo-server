# Matrix support chat

This fork's support chat uses Matrix rooms and client authentication. Element
and the Silo web client use independent Matrix devices for the same personal
account and canonical room. The server never stores a user's Matrix session
token, encryption keys or message bodies. This does not add chat screens to
unchanged Apple, Android, Roku or Jellyfin clients.

## Identity and admission

Linking requires a personal Silo login and a verified household profile. The
five-minute challenge is bound to that account, profile, login session and
configuration revision. A Matrix OpenID proof is exchanged only at the approved
homeserver. Successful proofs are retained as digests to prevent replay. No
display name, email address or client-supplied requester ID establishes identity.
One Matrix account can belong to only one active profile binding.

The proof exchange occurs outside database locks. Before persisting it, linking
rechecks profile authority and joins the same settings transaction lock used by
configuration writes. A proof started under a previous coordinator cannot
replace a link created under the current revision. Profile deletion purges links
and challenges; a fresh proof can reclaim a missing profile's orphaned binding
if its best-effort cleanup was interrupted.

A new link receives an opaque binding ID. The worker isolates agent context by
that ID. Unlinking, relinking, a changed profile PIN revision, account disablement
or a changed Matrix/worker identity stops admission. No positive decision may be
cached. Admission grants chat access; it does not grant catalog or operator
permissions. Any later application action needs its own current authorization.

The worker independently checks full current room state, membership continuity,
encryption and the actual sender device before processing and again before
replying. Silo's identity lookup cannot substitute for those checks. In particular,
an invitation's stripped state is insufficient. The worker requires the linked
person and configured bot, with no other joined or invited members, invite-only
access, joined history visibility, forbidden guest access and Megolm encryption.
Device enrollment and recovery are client responsibilities; login alone does not
recover encrypted history.

## Room bootstrap protocol

`POST /api/v2/support-chat/room` persists a pending challenge before contacting
the administrator-approved worker. The worker receives:

```json
{
  "binding_id": "<opaque UUID>",
  "matrix_user_id": "@person:example.test",
  "challenge": "<URL-safe random value>",
  "expires_at": "<RFC3339 UTC instant>"
}
```

The request goes to `POST /room-bindings` with
`X-Silo-Support-Worker-Key`. The worker acknowledges durable acceptance with 202,
creates a fresh encrypted private room, and invites exactly the linked identity.
It completes the binding with `POST /api/v2/support-chat/room-bindings/complete`,
using the separate `X-Silo-Support-Key` credential and the binding ID, challenge
and room ID. Completion returns 204. Concurrent requests coalesce; an expired
challenge can be renewed for the same binding. The worker must reconcile an
ambiguous room creation rather than create another room.

Silo atomically checks challenge expiry and configuration revision. An identical
completed callback is harmless, but cannot replace the room or restore an
unlinked account. Room IDs are unique across bindings. After the user joins and
device checks pass, `POST /api/v2/support-chat/admission` takes `sender`, `bot`
and `room_id`, authenticated with `X-Silo-Support-Key`. It returns `admitted`
and, only when admitted, `binding_id`. Both success and denial are uncached.
The service credentials never enter model context.

Before claiming queued room work or creating an invitation, the worker calls
`POST /api/v2/support-chat/room-bindings/check` with the binding ID and challenge,
authenticated by `X-Silo-Support-Key`. It requires a fresh, uncached `allowed`
decision for the exact binding and Matrix user. A pending response omits
`room_id`; a completed binding returns its canonical room for reconciliation.
Unlinking or revoked account/profile authority invalidates queued bootstrap
work as well as messages. Completion rechecks authority before committing the
room. Matrix side effects and Silo transactions are not one atomic operation.

## Configuration, persistence and transport

Configuration is disabled by default and stored as one encrypted value under
`support.matrix.config`. Origins must use HTTPS. The two directional service
keys are distinct; missing keys are generated once and returned only by that
save. Reads expose presence flags. Changing the homeserver, Matrix server name,
bot or worker origin creates a new configuration revision; rotating only service
keys preserves room identity and immediately changes accepted credentials.

Administrators configure these values in Settings → Support chat. The editor
reads `GET /api/v2/admin/support-chat/configuration` and saves with `PUT` and
the read's strong `If-Match` validator. The check and settings update share a
transaction lock, so a second administrator cannot overwrite a newer save.
Generated credentials stay in component memory until acknowledged; they never
enter query caches. An uncertain save requires an explicit reload before retry.

The worker reads `GET /api/v2/support-chat/worker-configuration` using
`X-Silo-Support-Key`. Its uncached response includes enabled, revision,
homeserver URL, Matrix server name, bot ID and Element URL. Configured identity
fields remain available while disabled for enrollment preparation. The response
contains no service keys, worker URL or Matrix credentials. The worker pins this
public configuration during reviewed enrollment and requires a fresh enabled
match before using its Matrix token, processing work or delivering a reply.
Configuration loss or drift stops it; a changed identity requires reviewed
enrollment rather than silently reusing an existing device store. Device tokens,
private keys, private account policy and inference credentials remain local to
the external worker deployment.

The native v2 capability endpoint reports configuration availability, not worker
health or launch readiness. Account operations use the normal profile and login
gates; worker operations use the separate service credential. All user linking
and room operations require the declared verified profile, and mutations reject
demo mode. OpenID challenges and proof-bearing submissions are non-retryable;
clients read connection state after an uncertain response.

Matrix client sync and encryption do not travel through the plugin HTTP RPC.
The Silo server mediates identity and room admission, while clients use the
approved Matrix API. Account/profile changes must stop the previous client and
hide its messages before another identity renders.

Backup restore discards links and pending challenges, requiring new consent.
Consumed proof digests are carried from the live server so restore cannot make
them reusable, including backups whose schema predates support chat. The
credential carry creates the replay ledger before startup applies the matching
idempotent migration. The configuration and service credentials remain paired with
the live server's approved endpoints. Conversation retention and encrypted
device recovery belong to Matrix and the isolated agent deployment.

## Browser client

The Support route loads the Matrix SDK and Rust crypto only when opened. Native
OAuth2 authorization uses PKCE and a single-use, ten-minute state bound to the
current Silo login session, origin and profile. Only a limited Matrix OpenID
proof reaches Silo. Matrix access and refresh tokens remain in tab session
storage; the encryption database has a random storage key kept with that tab's
credentials. An exclusive browser lock prevents concurrent use of a device
store. Account/profile changes discard credentials, stop sync and invalidate
queued work even if the same profile is selected again.

The client renders original text messages from the canonical encrypted room;
message edits are not displayed. It verifies full room privacy and membership,
refuses plaintext room sends, and limits outbound device messages to the linked
user and configured bot. Sending requires a verified local device and a verified
bot cross-signing identity. Verification advertises SAS only. The browser never
marks a device trusted merely because it appeared in a room. Restoring history
reads existing secret storage and key backup; it does not reset an account's
cross-signing keys or create a new backup.

The standalone Element client keeps its own device and recovery flow. Actual
Element/Silo interoperability, account and device provisioning, independent
trust enrollment, and bot cross-signing remain staging gates. Local fixtures
cover identity exchange, profile changes, persistent encryption keys and room
rejection; they do not establish production readiness.

## Bot identity enrollment

Signing the worker device proves that it belongs to the bot identity. It does
not prove that the user has verified that identity. Own-device SAS verifies the
user's browser device, not the bot. The bot's master identity must also become
verified through a supported interactive exchange.

[Element Web 1.12.36](https://github.com/element-hq/element-web/blob/v1.12.36/apps/web/src/components/views/right_panel/EncryptionPanel.tsx#L117)
initiates verification in the DM and requires SAS or QR participation. Its manual device dialog signs the account's own
devices; it provides no fingerprint-only flow for signing another user. The
worker's pinned Node crypto SDK 0.7.0 has no SAS responder. A proposed staging companion uses a
separate verified Element device on the dedicated SupportBot account. It can
cross-sign the worker device after an independent fingerprint comparison and
participate in human-confirmed SAS with approved users in the canonical room.

That companion can access support conversations and belongs to the trusted
chat boundary. Stock Element does not enforce Silo admission, so operators must
check the current authorized binding before staging enrollment; no automatic
invitation acceptance or verification confirmation is allowed. This is not an
unattended production enrollment flow. Public use still needs a compatible
responder and independently confirmed trust workflow, with no weakening of the
browser gate. No live companion or delivery is enabled by this design.

The offline interoperability proof exercises native worker signatures against
the browser's real Rust crypto checks. It verifies both the device-to-bot and
bot-to-user trust requirements. It injects the final user signature as fixture
state; it does not perform SAS, live sync or history recovery. Passing that
proof does not complete interactive enrollment or real cross-client staging.
