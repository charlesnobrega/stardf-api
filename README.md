# stardf-api

Companion backend for [StarDF-Anime](https://github.com/charlesnobrega/STARDF-Anime) — handles VIP subscriptions via LivePix and source suggestions via GitHub Issues.

## How it fits

```
StarDF-Anime (local app)
        │
        ├── POST /vip/validate ──────► stardf-api ──► SQLite (subscriptions)
        ├── POST /suggestions ───────► stardf-api ──► GitHub Issues
        │
LivePix (payment)
        │
        └── POST /webhook/livepix ──► stardf-api ──► SQLite (activate VIP)
```

## Endpoints

| Method | Path | Description |
|---|---|---|
| GET | `/health` | Service status |
| POST | `/vip/validate` | Check if an AniList user has active VIP |
| POST | `/webhook/livepix` | Receive LivePix subscription events |
| POST | `/suggestions` | Create a GitHub issue with a source suggestion |

### POST /vip/validate

```json
// Request
{ "anilist_id": 7742615 }

// Response
{ "active": true, "plan": "vip_monthly", "expires_at": "2026-05-01T00:00:00Z" }
```

### POST /webhook/livepix

Called automatically by LivePix when a subscription is created or cancelled.

```json
// Payload from LivePix
{
  "event": "new",
  "resource": { "id": "sub_abc123", "type": "subscription" }
}
```

Requires `X-Webhook-Secret` header matching `STARDF_WEBHOOK_SECRET`.

### POST /suggestions

```json
// Request
{
  "anilist_id": 113415,
  "anime_name": "Jujutsu Kaisen",
  "url": "https://animefire.io/animes/jujutsu-kaisen",
  "source_name": "AnimeFire"
}

// Response
{ "ok": true, "message": "Sugestão enviada com sucesso!", "issueUrl": "https://github.com/..." }
```

## Environment Variables

| Variable | Required | Description |
|---|---|---|
| `PORT` | No | Server port (default: 3000) |
| `DATABASE_URL` | No | SQLite path (default: stardf_vip.db) |
| `LIVEPIX_CLIENT_ID` | Yes | LivePix OAuth client ID |
| `LIVEPIX_CLIENT_SECRET` | Yes | LivePix OAuth client secret |
| `STARDF_WEBHOOK_SECRET` | Yes | Secret for LivePix webhook validation |
| `GITHUB_TOKEN` | Yes | Fine-grained token with `issues:write` on STARDF-Anime |
| `GITHUB_REPO_OWNER` | Yes | GitHub username (charlesnobrega) |
| `GITHUB_REPO_NAME` | Yes | Repository name (STARDF-Anime) |

## Local Development

```bash
cp .env.example .env
# Fill in the values
go run .
```

## Deployment (Railway)

1. Connect this repo to Railway
2. Add all environment variables in the Railway dashboard
3. Railway auto-deploys on push to `main`

The service URL will be: `https://stardf-api-production.up.railway.app`

## Security Notes

- Rate limiting: 30 requests/minute per IP (uses `X-Real-IP` from Railway proxy)
- Webhook validation uses `crypto/subtle.ConstantTimeCompare` — resistant to timing attacks
- Webhook endpoint is fail-closed: rejects all requests if `STARDF_WEBHOOK_SECRET` is not set
- No secrets are hardcoded — all loaded from environment variables

## License

[MIT](../source/LICENSE) — part of the StarDF-Anime ecosystem.
