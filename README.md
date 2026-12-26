# NimbleVoice Backend

A modular real-time Go backend for voice rooms, WebRTC mesh signaling, chat, and language practice. Built with **Gin**, **GORM**, **PostgreSQL**, **Socket.IO v4 (`gsocketio`)**, **Uber Zap**, **Google ID Token Verification**, and **JWT + Rotating Refresh Sessions**.

---

## 🚀 Features

- **Feature-Based Modular Monolith**: NestJS-style Go modules (`auth`, `room`, `chat`, `user`, `topic`, `stats`, `webrtc`) with typed real-time contracts in `internal/contracts/`.
- **Real-Time Signaling & Lobby Sync**: Pure Go Socket.IO v4 (`gsocketio`) mounted at `/socket.io/` for:
  - Live lobby events (`lobby.room_created`, `lobby.room_updated`, `lobby.room_deleted`)
  - WebRTC mesh signaling (`webrtc.offer`, `webrtc.answer`, `webrtc.ice_candidate`)
  - Multi-user concurrent screen sharing (`screen_share.start`, `screen_share.stop`, `screen_share.policy`)
  - Voice state (`voice.mute`, `voice.speaking`) and moderation (`moderation.lock_room`, `moderation.kick_participant`, `moderation.mute_participant`)
  - Live presence counters
- **Authentication & Sessions**:
  - Guest one-click entry, Email/Password register & login, and **Google Sign-In** (`POST /api/v1/auth/google` via `google.golang.org/api/idtoken`).
  - Short-lived (15 min) HS256 access JWTs bound to `sub` and `sid`.
  - Durable PostgreSQL sessions (`auth_sessions`, `auth_refresh_tokens`, `auth_identities`, `auth_challenges`) with rotating SHA-256 hashed refresh tokens in `HttpOnly`, `SameSite=Lax` (`__Host-nimble_refresh` + `Secure` in production) cookies and reuse detection.
  - Endpoints: `/guest`, `/register`, `/login`, `/google`, `/refresh`, `/session`, `/profile`, `/logout`, `/logout-all`.
  - Password hashing with Bcrypt, rate limiting via **Tollbooth**, and strict CORS origin allowlisting.
- **Voice Room Lifecycle & Host Reservation**:
  - `host_id` stays reserved as the **Original Host**; `current_host_id` tracks the active **Acting Host** when the original host leaves.
  - Original host can always re-enter a locked room and automatically reclaims host power.
  - Acting Host can lock/unlock, kick, mute, and manage screen-share policy; Update/Delete/Transfer remain Original Host-only.
- **Persistence & ORM**:
  - **GORM** with PostgreSQL driver and `AutoMigrate`.
  - Collision-resistant **CUID** primary keys.
- **WebRTC ICE / Optional Coturn**: Dynamic ICE server endpoint (`GET /api/v1/webrtc/ice-servers`) supporting STUN and optional time-limited TURN credentials.
- **Media & Avatar Uploads**: Validated multipart file uploader with static serving under `/uploads`.
- **API Documentation**: Swagger (OpenAPI) UI with persisted Bearer auth at `/swagger/index.html` (gated by `SWAGGER_ENABLED`).
- **Structured Logging**: Uber **Zap** with **Lumberjack** log rotation.
- **Graceful Shutdown**: Connection draining on `SIGINT`/`SIGTERM`.

---

## 📁 Directory Structure

```text
nimble-voice-backend/
├── cmd/
│   └── server/
│       └── main.go               # Application entry point & lifecycle
├── config/
│   ├── config.go                 # Environment configuration loader & validation
│   └── config_test.go
├── db/
│   ├── db.go                     # PostgreSQL connection & AutoMigrate
│   └── db_test.go
├── docs/                         # Generated Swagger / OpenAPI docs
│   ├── docs.go
│   ├── swagger.json
│   └── swagger.yaml
├── domain/                       # GORM entities
│   ├── auth.go                   # AuthIdentity, AuthSession, AuthRefreshToken, AuthChallenge
│   ├── chat_message.go           # Room chat message entity
│   ├── participant.go            # Room participant tracking
│   ├── room.go                   # Audio room entity (host_id + current_host_id)
│   ├── topic_prompt.go           # Conversation practice topics
│   └── user.go                   # User entity with bcrypt hashing
├── internal/
│   └── contracts/                # Canonical Socket.IO event names, DTOs, envelopes & interfaces
│       ├── contracts_test.go
│       ├── dto.go
│       ├── envelope.go
│       ├── events.go
│       └── interfaces.go
├── middleware/
│   ├── auth.go                   # JWT verification & claims injector
│   ├── logger.go                 # Zap HTTP request logging
│   └── rate_limiter.go           # Tollbooth rate-limiting middleware
├── module/
│   ├── router.go                 # Gin engine, CORS, Swagger & Socket.IO mount
│   ├── router_test.go
│   └── v1/
│       ├── routes.go             # API v1 module aggregator (also aliased at /api)
│       ├── auth/                 # Guest, Email, Google Sign-In, refresh & logout
│       ├── chat/                 # Room backchannel messaging
│       ├── room/                 # Voice room lifecycle (CRUD, join, leave, host reclaim)
│       ├── stats/                # Real-time network & online counters
│       ├── topic/                # Conversation starters & practice topics
│       ├── user/                 # Profile, portfolio & avatar upload
│       └── webrtc/               # Dynamic STUN/TURN ICE server configuration
├── pkg/
│   ├── cron/                     # Background job scheduler
│   └── logger/                   # Zap logger initialization & rotation
├── server/
│   ├── presence.go               # WebSocket presence handler
│   ├── presence_store.go         # In-memory presence tracking
│   ├── presence_store_test.go
│   ├── socket.go                 # Socket.IO v4 engine, signaling & moderation
│   ├── socket_test.go
│   └── test_main_test.go
├── utils/
│   ├── fileutil/                 # Upload validation & file handling
│   ├── httpx/                    # Standardized JSON response & validation helpers
│   └── jwt/                      # HS256 access token generation & validation
├── uploads/                      # Uploaded files (avatars, attachments)
├── tmp/                          # Air live-reload build output (ignored by Git)
├── .air.toml                     # Air live-reload configuration
├── .env.example                  # Environment variable template
├── go.mod / go.sum
└── README.md
```

---

## 🛠️ Prerequisites

- **Go**: 1.26+ (1.23+ compatible)
- **PostgreSQL**: 14+
- **Git**

---

## ⚙️ Environment Configuration

1. Copy the template:

   **Windows PowerShell:**
   ```powershell
   Copy-Item .env.example .env
   ```

   **Linux / macOS / Git Bash:**
   ```bash
   cp .env.example .env
   ```

2. Update `.env` with your local values (never commit `.env`):
   - `DB_PASSWORD` — required (no hardcoded fallback).
   - `JWT_SECRET` — required (`>= 32` random chars in production, e.g. `openssl rand -hex 32`).
   - `GOOGLE_CLIENT_ID` — OAuth 2.0 Web Client ID for `POST /api/v1/auth/google` (no client secret needed).
   - `CORS_ALLOWED_ORIGINS` — exact frontend origins (e.g. `http://localhost:3000`).
   - `WEBRTC_STUN_URLS` / `TURN_ENABLED` — optional Coturn config for WebRTC relay.

---

## ⚡ Development with Air (Live-Reload)

```bash
go install github.com/air-verse/air@latest
air
```

Air reads [.air.toml](file:///d:/comeBack/2026/voicerooms/nimble-voice-backend/.air.toml), rebuilds `./cmd/server` into `./tmp/main.exe` (Windows) or `./tmp/main` (Linux/macOS), and restarts automatically on changes.

---

## 🏗️ Build, Run & Test

```powershell
# Run directly without Air
go run ./cmd/server

# Build binary (Windows)
go build -o bin/server.exe ./cmd/server

# Optimized production build
go build -ldflags="-s -w" -o bin/server.exe ./cmd/server

# Build check
go build ./...

# Run unit tests
go test ./config/... ./db/... ./internal/contracts/... ./module/... ./server/... ./utils/...
```

### API Base Paths & Docs
- REST API: `http://localhost:8080/api/v1` (also aliased at `/api`)
- Socket.IO v4: `http://localhost:8080/socket.io/`
- Health check: `GET http://localhost:8080/health`
- Swagger UI: `http://localhost:8080/swagger/index.html` (when `SWAGGER_ENABLED=true`)
