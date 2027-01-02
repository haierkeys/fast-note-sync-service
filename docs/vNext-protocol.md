# Fast Note Sync vNext Protocol Contract (Server `3.10.0+`)

> Core principle: **无限趋近于日常超速，绝对完整，绝对无感** (ultra-fast daily sync, absolute data integrity, completely imperceptible UX).
> Goal: Move protocol authority (`clientOpId` correlation, idempotent operation receipts, monotonic server revisions, structured conflict facts, version gating) to the server so clients no longer guess ACK ownership or accumulate heavy defensive state.

---

## 1. Handshake, Capability Advertisement & Version Gate

### 1.1 Client WebSocket Upgrade Query
Clients connect to `/api/user/sync` with:
- `protocol=protobuf`
- `pv=3` (vNext clients; `pv=2` legacy pipelined clients; `<2` legacy v1 clients)
- `pb=1` or `pb=0`
- `client=obsidianPlugin` (or `web` / `desktop` / `mobile`)
- `clientName=<url-encoded device name>`
- `clientVersion=<semver, e.g. 3.3.0>`

### 1.2 `Authorization` ACK Capability Block
Always sent as a JSON text frame `Authorization|{...}`. Alongside existing fields (`version`, `syncWindow`, `syncReceipts`, `syncReplay`, `syncSequence`, `syncUpChunkNum`, `syncDownChunkNum`, `pipelineWindowUp`, `pipelineWindowDown`, `protobufAck`), vNext servers advertise:

```json
{
  "protocolVersion": 3,
  "clientOpId": true,
  "conflictSnapshot": true,
  "resourceHeads": true,
  "commitProtocol": {
    "enabled": true,
    "version": 1,
    "note": true,
    "resource": true,
    "requireNoteCommit": false,
    "requireResourceCommit": false,
    "tombstoneRevision": true,
    "revisionFormat": "sha256:lastTime:mtime:bytes"
  },
  "minClientVersion": "",
  "minProtocolVersion": 0
}
```

- **Transition (Hybrid) Mode** (default in `config.yaml`: `enable-commit-protocol: true`, `require-note-commit: false`, `require-resource-commit: false`):
  - vNext clients use conditional `*Commit*` actions with full `operation_receipt`, crash recovery, `SyncOutbox → SyncJournal`, and structured `ConflictSnapshot`.
  - Legacy clients (`<= 3.2.18`) continue working seamlessly with legacy actions (`NoteModify`, etc.) and Scheme A `clientOpId` echo.
- **Strict Mode** (`require-note-commit: true`, `require-resource-commit: true`):
  - Legacy WS write actions are rejected with `details: "COMMIT_REQUIRED"` / `"NOTE_COMMIT_REQUIRED"`.
  - `NoteSync`/`FileSync`/`FolderSync` accept `direction: "pull"` only; `SettingSync` rejects `delSettings`; `SettingClear` is blocked.

### 1.3 Minimum Client / Protocol Version Gate
Configured via `server.min-client-version` (semver, e.g. `"3.3.0"`) and/or `server.min-protocol-version` (int, e.g. `3`).

Enforced before any sync or write at `Authorization`, `ClientInfo`, and `NewMessageInterceptor`:
- Error code: **`316`** (`ErrorClientVersionTooOld`), `status: false`.
- `details`: `"CLIENT_VERSION_TOO_OLD"` or `"PROTOCOL_VERSION_TOO_OLD"`.
- `data`:
  ```json
  {
    "reason": "CLIENT_VERSION_TOO_OLD",
    "minClientVersion": "3.3.0",
    "minProtocolVersion": 3,
    "clientVersion": "3.2.18",
    "clientProtocolVersion": 2,
    "serverVersion": "3.10.0",
    "upgradeRequired": true
  }
  ```
- WebSocket close frame after flushing error:
  - For `pv >= 3`: close code **`4426`**, reason **`ClientVersionTooOld`**.
  - For `pv <= 2`: close code `1000`, reason `AuthorizationFaild` (stops reconnect storms even on legacy `<= 3.2.18` plugins).
- **Client requirement**: On `code === 316` or close `4426` / `ClientVersionTooOld`, enter **Safe Blocked State** — stop reconnecting, perform zero uploads/downloads/watermark resets/local edits, and surface an actionable upgrade notice.

---

## 2. Authoritative Canonical `revision`

Every resource path has an authoritative revision token:
- **Never existed**: `"absent"`
- **Live resource**: `"sha256:" + hex(sha256(fmt.Sprintf("%d:%d:", lastTime, mtime) + rawBytes))`
  - Note & Setting: UTF-8 content bytes (no line-ending normalization)
  - File (Attachment): raw file bytes
  - Folder: empty bytes `""`
- **Soft-deleted tombstone**: `"deleted:" + decimal(lastTime)` (e.g. `"deleted:1735100000123"`)

Where `revision` is returned:
- All 11 `*CommitAck` / `*ModifyAck` / `*UploadAck` / `*RenameAck` / `*DeleteAck` responses (JSON `revision` + Protobuf field `5`). Replayed ACKs replay the exact committed `revision` from `operation_receipt`.
- Sync/broadcast messages: `NoteSyncModify`, `NoteSyncRename`, `NoteSyncMtime`, `SettingSyncModify`, `SettingSyncMtime`, `FolderSyncModify`, `FolderSyncRename`, `FileSyncUpdate` (from commits), `FileSyncRename`, `FileSyncMtime`.
- Every `REVISION_CHANGED` `ConflictSnapshot`.
- `ResourceHeadsAck` batch queries.

---

## 3. Conditional Idempotent Commit Actions (4 Domains)

| Domain | Create / Update | Delete | Rename |
|---|---|---|---|
| Note | `NoteCommit` → `NoteCommitAck` | `NoteCommitDelete` → `NoteCommitDeleteAck` | `NoteCommitRename` → `NoteCommitRenameAck` |
| Setting | `SettingCommit` → `SettingCommitAck` | `SettingCommitDelete` → `SettingCommitDeleteAck` | — |
| File | `FileCommit` → `FileUpload` → binary `00` chunks → `FileCommitAck` | `FileCommitDelete` → `FileCommitDeleteAck` | `FileCommitRename` → `FileCommitRenameAck` |
| Folder | `FolderCommit` → `FolderCommitAck` | `FolderCommitDelete` → `FolderCommitDeleteAck` | `FolderCommitRename` → `FolderCommitRenameAck` |

### 3.1 Common Rules
- `clientOpId`: required, `^[A-Za-z0-9_.:-]{1,128}$`. Generate a new UUID per distinct user intent; retain the exact `clientOpId` and payload across retries/reconnects (`context` may change).
- **Idempotent replay**: Resending an already-committed `clientOpId` with identical semantic payload returns the original ACK (`lastTime`, `path`, `pathHash`, `clientOpId`, `revision`) without re-mutating state or re-broadcasting.
- **Reuse conflict**: Reusing a committed `clientOpId` with a different semantic payload fails with `details: "OP_ID_REUSED"` (non-retryable — drop retry and generate a new op ID for new intent).
- **Create vs Update vs Tombstone Recreation**:
  - Create on never-existing path: `baseHash: "absent"`. (Rejects tombstones so stale offline devices cannot resurrect deleted items!)
  - Recreate on acknowledged tombstone: `baseHash: "deleted:<tombstoneLastTime>"`.
  - Update / Delete / Rename existing live item: `baseHash: "sha256:<64-hex>"`.
- **Structural commits (`*CommitDelete`, `*CommitRename`)** use `StructureCommitRequest` (JSON and `internal/proto/v1/structure.proto`):
  - `{ vault, path, oldPath, baseHash, targetBaseHash?, context, clientOpId }`
  - `baseHash` validates the source object (`oldPath` for rename, `path` for delete).
  - For rename, `targetBaseHash` is optional (`""` or `"absent"` requires destination absent; `"deleted:<ts>"` allows renaming onto an explicitly acknowledged destination tombstone).
- **`FileCommit` manifest & fast-fail**:
  - Uses `NoteModifyOrCreateRequest` payload where `content = "<decimalByteSize>:<64-hex-sha256>"` and `contentHash` is the existing compatible rolling/sample hash.
  - Server checks `baseHash` **before** issuing `FileUpload` so stale revisions fail immediately with `ConflictSnapshot` without transferring attachment chunks!
  - Same `clientOpId` retry while upload session is active reuses the session; a different `clientOpId` on the same path fails with `details: "UPLOAD_IN_PROGRESS"`.

---

## 4. Structured `ConflictSnapshot` on `REVISION_CHANGED`

When any `*Commit*` precondition fails, the server replies on the matching `*Ack` action with:
- `status: false`
- `code`: `441` (`ErrorNoteConflict`) for Note commits; `530` (`ErrorSyncConflict`) for Setting/File/Folder commits
- `details`: `"REVISION_CHANGED"`
- `data` (JSON object; over Protobuf connections encoded as UTF-8 JSON bytes inside `WSResponse.data` with `status=false`):

```json
{
  "path": "notes/foo.md",
  "clientOpId": "op-uuid",
  "reason": "REVISION_CHANGED",
  "conflict": {
    "cause": "modified",
    "kind": "note",
    "path": "notes/foo.md",
    "pathHash": "...",
    "exists": true,
    "deleted": false,
    "revision": "sha256:...",
    "lastTime": 1735100000123,
    "mtime": 1735100000000,
    "ctime": 1735090000000,
    "size": 128,
    "contentHash": "...",
    "content": "authoritative remote text (note/setting <= 256 KiB)",
    "contentOmitted": false
  }
}
```

Possible `conflict.cause` values:
- `"modified"` — live resource exists with a different revision
- `"already_exists"` — create (`baseHash: "absent"`) collided with an existing live resource
- `"deleted"` — target/source is currently a soft-deleted tombstone (`revision: "deleted:<lastTime>"`)
- `"not_found"` — resource does not exist (`revision: "absent"`)
- `"target_exists"` — rename destination already exists (live or unacknowledged tombstone; `conflict.path` is the destination path)
- `"folder_not_empty"` — folder delete/rename blocked because live children exist
- `"parent_missing"` — folder create/rename parent does not exist (`conflict.path` is the missing parent)
- `"invalid_target"` / `"ambiguous_path"`

---

## 5. On-Demand Baseline Hydration: `ResourceHeads`

Action: `ResourceHeads` → `ResourceHeadsAck` (JSON payload inside text or Protobuf envelope; max 200 paths per request; RBAC-checked by `kind`: `note`/`folder` → `note_r`, `file` → `file_r`, `setting` → `config_r`).

Request:
```json
{
  "vault": "MyVault",
  "kind": "note",
  "paths": ["a.md", "b.md"],
  "context": "ctx-1"
}
```

Response (`ResourceHeadsAck`, `code: 1`, `status: true`):
```json
{
  "kind": "note",
  "items": [
    {
      "path": "a.md",
      "pathHash": "...",
      "exists": true,
      "deleted": false,
      "revision": "sha256:...",
      "lastTime": 1735100000123,
      "mtime": 1735100000000,
      "ctime": 1735090000000,
      "size": 42,
      "contentHash": "..."
    },
    {
      "path": "b.md",
      "pathHash": "...",
      "exists": false,
      "deleted": false,
      "revision": "absent"
    }
  ]
}
```

Use `ResourceHeads` only lazily for paths lacking a cached `revision` (e.g., first edit/delete/rename after upgrading from `3.9.0`), keeping daily startup sync overhead at zero.

## Rollout and upstream review

Treat this as a breaking architectural proposal for upstream review. Conditional writes, receipts, tombstone revisions and journal replay change the authority for conflict decisions across all four resource types. Maintainers should evaluate storage growth, mixed-version behavior, crash recovery and rollback separately from the client settings and conflict UI redesign. Review the UI as a separate proposal. Keep the Altered minimum-version gate, code 316 and its in-place updater out of upstream PRs.

Before enforcing a minimum version, publish and verify the matching plugin ZIP. A blocked 3.2.18 client has no automatic upgrade prompt. Select the Altered update source and use **Debug → Install specific version** with **3.3.0**. The normal update badge needs release metadata from a prior connection. Retain a backup of the database, configuration and storage before switching binaries.
