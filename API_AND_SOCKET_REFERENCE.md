# NimbleVoice Backend — REST Routes, Swagger & Socket.IO Reference

A quick reference of every **REST endpoint**, **how Swagger works**, and every **Socket.IO keyword** in `nimble-voice-backend`.

---

## 1. REST API Routes

Base URLs: `http://localhost:8080/api/v1` (also aliased at `http://localhost:8080/api`).

### Root Routes (`module/router.go`)
| Method | Path | Auth | Purpose |
| :--- | :--- | :--- | :--- |
| `GET` | `/health` | Public | Health check (`status`, `time`) |
| `GET` | `/swagger/index.html` | Public | Swagger UI (only mounted when `SWAGGER_ENABLED=true`) |
| `GET` | `/uploads/*` | Public | Static serving for uploaded avatars & attachments |
| `GET/POST/OPTIONS` | `/socket.io/*` | JWT handshake | Socket.IO v4 gateway |

### Auth (`/auth`)
| Method | Path | Auth | Purpose |
| :--- | :--- | :--- | :--- |
| `POST` | `/auth/guest` | Public | Creates a guest user, DB session, refresh cookie, and 15m JWT |
| `POST` | `/auth/register` | Public | Registers email/password user (`is_verified=false`), creates session + cookie + JWT |
| `POST` | `/auth/login` | Public | Verifies password, creates session + cookie + JWT |
| `POST` | `/auth/google` | Public | Verifies Google `credential` ID token, looks up `(google, sub)`, creates session + cookie + JWT (never auto-links by email) |
| `POST` | `/auth/refresh` | Refresh Cookie | Rotates refresh token, detects reuse, returns fresh 15m JWT |
| `GET` | `/auth/session` | Optional Bearer | Returns `{ authenticated, user }` |
| `GET` | `/auth/profile` | **Bearer JWT** | Returns full profile + total rooms joined |
| `POST` | `/auth/logout` | Cookie / Bearer | Revokes current session & clears cookies |
| `POST` | `/auth/logout-all` | **Bearer JWT** | Revokes all sessions for the user & clears cookies |

### Rooms (`/rooms` and `/room`)
| Method | Path | Auth | Purpose |
| :--- | :--- | :--- | :--- |
| `GET` | `/rooms` | Public | Lists active (`!= ENDED`) rooms with filters (`lang`, `query`, `page`, `limit`) |
| `POST` | `/rooms` | **Bearer JWT** | Creates room (`host_id` = `current_host_id` = creator) & broadcasts `lobby.room_created` |
| `GET` | `/rooms/:id` | Public | Gets room details & participants |
| `PATCH` | `/rooms/:id` | **Original Host** | Updates room properties |
| `DELETE` | `/rooms/:id` | **Original Host** | Closes/deletes room |
| `POST` | `/rooms/:id/join` | **Bearer JWT** | Joins room (original host bypasses lock & reclaims `current_host_id`) |
| `POST` | `/rooms/:id/leave` | **Bearer JWT** | Leaves room; promotes Acting Host or ends room + broadcasts `lobby.room_deleted` |

### Chat, User, Topics, Stats & WebRTC
| Method | Path | Auth | Purpose |
| :--- | :--- | :--- | :--- |
| `GET` | `/rooms/:id/messages` | Public | Fetches room chat history |
| `POST` | `/rooms/:id/messages` | **Bearer JWT** | Persists message & broadcasts `chat.message_created` |
| `PATCH` | `/users/portfolio` | **Bearer JWT** | Updates user language/CEFR portfolio |
| `GET` | `/users/stats` | **Bearer JWT** | Gets user speaking stats |
| `GET` | `/users/:userId` | Public | Gets public user info |
| `GET` | `/topics/prompts` | Public | Returns conversation starter decks |
| `GET` | `/stats/network` | Public | Returns live online count & active room stats |
| `GET` | `/webrtc/ice-servers` | **Bearer JWT** | Returns STUN + optional time-limited TURN servers |

---

## 2. How Swagger Works

1. **Source Annotations:** Each module has a `*.swagger.go` file with Swaggo godoc comments describing routes, parameters, DTOs, and responses.
2. **Generated Files:** Swaggo compiles those annotations into:
   - `docs/docs.go`
   - `docs/swagger.json`
   - `docs/swagger.yaml`
3. **Runtime Mount (`module/router.go`):**
   - Only enabled when `SWAGGER_ENABLED=true` in `.env`.
   - Open `http://localhost:8080/swagger` (redirects to `/swagger/index.html`).
   - `PersistAuthorization: true` is turned on — click **Authorize** and enter `Bearer <your_jwt>` to test protected routes across page refreshes.

---

## 3. Socket.IO Keywords (`internal/contracts/events.go`)

Every **server → client** event is wrapped in a `ServerEventEnvelope` (`schemaVersion`, `eventId`, `event`, `roomId`, `version`, `occurredAt`, `data`). Every **client → server** command returns a correlated **`command.ack`**.

### Client → Server Commands (Frontend emits)
| Keyword | Purpose |
| :--- | :--- |
| `lobby.join` / `lobby.leave` | Subscribe/unsubscribe to live lobby updates |
| `presence.request` | Request current online count snapshot |
| `room.join` / `room.leave` | Join/leave a room's Socket.IO channel & WebRTC mesh |
| `webrtc.offer` / `webrtc.answer` / `webrtc.ice_candidate` | Relay WebRTC SDP/ICE between peers in the same room |
| `voice.mute` / `voice.speaking` | Update mute/deafen and speaking indicator |
| `screen_share.start` / `screen_share.stop` | Start/stop screen share (host can pass `targetUserId` to stop another user) |
| `screen_share.policy` | Host toggles whether non-hosts can share their screen (`{ roomId, allowed }`) |
| `chat.react` | Add/toggle emoji reaction on a chat message |
| `moderation.mute_participant` | Host mutes a participant |
| `moderation.kick_participant` | Host kicks a participant |
| `moderation.lock_room` | Host locks/unlocks the room |
| `mesh.ping` | Latency ping/telemetry |

### Server → Client Events (Backend emits)
| Keyword | Purpose |
| :--- | :--- |
| `command.ack` | Ack/error reply for any client command |
| `presence.snapshot` / `presence.updated` | Online user count |
| `lobby.room_created` / `lobby.room_updated` / `lobby.room_deleted` | Real-time lobby room cards |
| `room.snapshot` | Full room state sent on `room.join` |
| `room.member_joined` / `room.member_left` | Participant list changes |
| `room.settings_updated` / `room.deleted` / `room.host_changed` | Room lifecycle & host transfer/reclaim |
| `voice.mute_changed` / `voice.speaking_changed` | Live mic & speaking wave state |
| `webrtc.offer` / `webrtc.answer` / `webrtc.ice_candidate` | Forwarded WebRTC signaling |
| `screen_share.started` / `screen_share.stopped` / `screen_share.policy_updated` | Multi-user screen share & host policy |
| `chat.message_created` / `chat.reaction_updated` | Live chat messages & reactions |
| `moderation.participant_kicked` / `moderation.room_locked` | Moderation actions |
