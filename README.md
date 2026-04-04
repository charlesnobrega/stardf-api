# stardf-api

API de backend do StarDF-Anime — gerencia VIP e webhooks do LivePix.

## Endpoints

| Método | Path | Descrição |
|--------|------|-----------|
| GET | /health | Status da API |
| POST | /vip/validate | Verifica se um AniList ID tem VIP ativo |
| POST | /webhook/livepix | Recebe eventos do LivePix (assinaturas) |

## Deploy no Railway

### 1. Criar conta e projeto
- Acesse https://railway.app
- Crie uma conta (pode usar GitHub)
- Clique em "New Project" → "Deploy from GitHub repo"
- Selecione este repositório, pasta `stardf-api`

### 2. Variáveis de ambiente no Railway
No painel do projeto, vá em "Variables" e adicione:

```
LIVEPIX_CLIENT_ID=seu_client_id
LIVEPIX_CLIENT_SECRET=seu_client_secret
DATABASE_URL=stardf_vip.db
PORT=3000
STARDF_WEBHOOK_SECRET=um_segredo_aleatorio_forte
```

### 3. Configurar domínio
- No Railway, vá em "Settings" → "Networking" → "Generate Domain"
- Você receberá uma URL tipo: `https://stardf-api-production.up.railway.app`

### 4. Configurar no LivePix
- URL de notificações: `https://sua-url.railway.app/webhook/livepix`

### 5. Configurar no app StarDF
Adicione a variável:
```
STARDF_API_URL=https://sua-url.railway.app
```

## Formato do subscriber no LivePix

Ao criar uma assinatura, o campo `subscriber.username` deve ser:
```
anilist:{anilist_id}
```
Exemplo: `anilist:7742615`

Isso permite que o webhook identifique automaticamente qual usuário ativar o VIP.
