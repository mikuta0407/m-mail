# m-mail 詳細設計（Web IMAP/SMTP クライアント / GmailクローンUI）

## 目的
- Webブラウザから使えるIMAP/SMTPメールクライアントを提供する（Roundcube相当）。
- UIはGmailクローン（3ペイン/1ペイン切替、検索バー、スレッド表示、Composeモーダル等）。
- 複数プロバイダ（汎用IMAP/SMTP）に対応できる土台を作る。

## 前提・制約
- ブラウザはIMAP/SMTPに直接接続できないため、**バックエンドがIMAP/SMTPへ接続**し、フロントはHTTP/WebSocket等で操作する。
- 取り扱うデータは機密（本文/添付/認証情報）。セキュリティ設計が必須。

---

## スコープ（初期MVP）
### In（MVP）
- アカウント追加（IMAP/SMTP ホスト/ポート/暗号化/ユーザ名/パスワード）
- メールボックス一覧（INBOX/Sent/Drafts/Trash 等）、未読数
- メッセージ一覧（カーソルページング、未読/スター/フラグ）
- メッセージ閲覧（HTML/テキスト、添付DL、インライン画像は安全に扱う）
- 作成・送信（SMTP）、下書き保存、返信/転送
- 送信後にSentへ反映（IMAP APPEND か provider依存ロジック）
- 最低限のサーバサイド検索（IMAP SEARCH）
- 通知: 特定メールボックスの新着のみ通知（アプリ内 + ブラウザ通知）

### Out（MVPではやらない）
- OAuth2認証
- 完全オフライン、全文検索インデックス、機械学習分類
- 共有メールボックス/Delegation/管理機能

---

## 技術スタック（確定）

### Backend（Go）
| 用途 | ライブラリ | バージョン目安 |
|------|-----------|--------------|
| 言語 | Go | 1.22+ |
| HTTP router | chi | v5 |
| DB driver | pgx/v5 | v5 |
| Migration | goose | v3 |
| IMAP | emersion/go-imap | v2 |
| MIME解析 | emersion/go-message | latest |
| HTMLサニタイズ | microcosm-cc/bluemonday | latest |
| パスワードハッシュ | golang.org/x/crypto (bcrypt) | - |
| 暗号化 | 標準 crypto/aes + crypto/cipher (AES-GCM) | - |
| セッション | gorilla/sessions (cookie store) | v1 |
| CSRF | gorilla/csrf | v1 |
| ログ | log/slog (標準) | - |

### Frontend（React）
| 用途 | ライブラリ | バージョン目安 |
|------|-----------|--------------|
| フレームワーク | React + TypeScript | React 18 |
| ビルド | Vite | v5 |
| データ取得 | TanStack Query | v5 |
| スタイリング | Tailwind CSS | v3 |
| UIコンポーネント | Radix UI | latest |
| フォーム | React Hook Form | v7 |
| SSEクライアント | ブラウザ標準 EventSource | - |

### インフラ（Dev）
- PostgreSQL 16（docker-compose）
- APIサーバ: `:8080`
- Workerは同プロセス内 goroutine 起動（MVP）

---

## リポジトリ構成

```
m-mail/
├── cmd/
│   ├── api/
│   │   └── main.go          # APIサーバ起動（worker goroutineも起動）
│   └── worker/
│       └── main.go          # standalone worker（将来用）
├── internal/
│   ├── api/
│   │   ├── handler/         # HTTPハンドラ
│   │   ├── middleware/      # auth, csrf, ratelimit
│   │   └── routes.go        # ルーティング定義
│   ├── auth/
│   │   ├── session.go       # セッション管理
│   │   └── csrf.go          # CSRF
│   ├── imap/
│   │   ├── client.go        # IMAP接続・再接続・mutex排他制御
│   │   ├── manager.go       # アカウントごとの接続ライフサイクル管理
│   │   ├── sync.go          # 起動時フォルダ一覧取得
│   │   ├── fetch.go         # ヘッダ/本文/パート取得
│   │   ├── flags.go         # フラグ操作
│   │   ├── append.go        # IMAP APPEND（Sent/Drafts）
│   │   └── idle.go          # IDLE/NOOPループ
│   ├── smtp/
│   │   ├── sender.go        # SMTP送信
│   │   └── outbox.go        # outboxキュー処理
│   ├── mime/
│   │   ├── parse.go         # MIME解析
│   │   └── sanitize.go      # HTML サニタイズ
│   ├── storage/
│   │   └── db/              # リポジトリ層（pgx）
│   │       ├── users.go
│   │       ├── accounts.go
│   │       ├── mailboxes.go
│   │       └── outbox.go
│   ├── notify/
│   │   └── sse.go           # SSEブローカー
│   └── config/
│       └── config.go        # env読み込み
├── apps/web/                # React(Vite) フロント
│   ├── src/
│   │   ├── components/
│   │   │   ├── layout/      # AppShell, Sidebar, TopBar
│   │   │   ├── mailbox/     # MailboxList, MessageList
│   │   │   ├── message/     # MessageView, MessageItem
│   │   │   └── compose/     # ComposeModal
│   │   ├── hooks/           # useMessages, useMailboxes, useSSE
│   │   ├── api/             # APIクライアント関数
│   │   ├── store/           # Context or Zustand
│   │   └── pages/           # ルートページコンポーネント
│   ├── package.json
│   └── vite.config.ts
├── db/
│   └── migrations/          # gooseマイグレーションファイル
├── docker-compose.yml
├── .env.example
└── Makefile
```

---

## キャッシュ方針

**MVP ではメッセージをDBにキャッシュしない。** メール一覧・本文・添付はすべてリクエスト時にIMAPから直接取得する。

| データ | 保存先 | 理由 |
|--------|--------|------|
| ユーザ・アカウント設定 | DB | 必須 |
| メールボックス一覧・同期状態 | DB | UIDVALIDITY追跡に必須 |
| 送信キュー（outbox） | DB | 冪等でないSMTPのリトライに必須 |
| 通知設定 | DB | ユーザ設定の永続化 |
| **メッセージヘッダ・本文** | **なし（毎回IMAP）** | キャッシュしない |
| **添付ファイル** | **なし（IMAPからストリーミング）** | キャッシュしない |

将来キャッシュを追加する場合は `messages` / `attachments` テーブルを後から追加する。
`mailboxes.uid_validity` / `last_uid` は将来の増分同期の起点として今から保持しておく。

---

## DBスキーマ（詳細）

### マイグレーションツール: goose（SQLファイル形式）

```sql
-- users
CREATE TABLE users (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  email       TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- accounts（メールアカウント設定）
CREATE TABLE accounts (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id        UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  display_name   TEXT NOT NULL DEFAULT '',
  imap_host      TEXT NOT NULL,
  imap_port      INTEGER NOT NULL,
  imap_tls       TEXT NOT NULL CHECK (imap_tls IN ('tls', 'starttls', 'none')),
  smtp_host      TEXT NOT NULL,
  smtp_port      INTEGER NOT NULL,
  smtp_tls       TEXT NOT NULL CHECK (smtp_tls IN ('tls', 'starttls', 'none')),
  username       TEXT NOT NULL,
  secret_encrypted BYTEA NOT NULL,  -- AES-GCM(password), nonce included
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- mailboxes（IMAPフォルダ一覧 + 将来の増分同期用状態）
CREATE TABLE mailboxes (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id    UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  name          TEXT NOT NULL,            -- e.g. "INBOX", "Sent"
  delimiter     TEXT NOT NULL DEFAULT '/',
  attributes    TEXT[] NOT NULL DEFAULT '{}',  -- e.g. ["\Sent", "\NoInferiors"]
  uid_validity  BIGINT NOT NULL DEFAULT 0,     -- 将来のキャッシュ導入時に使用
  last_uid      BIGINT NOT NULL DEFAULT 0,     -- 将来のキャッシュ導入時に使用
  last_sync_at  TIMESTAMPTZ,
  UNIQUE(account_id, name)
);

-- outbox（送信キュー）
CREATE TABLE outbox (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id    UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sending', 'sent', 'failed')),
  mime_raw      BYTEA NOT NULL,       -- 生MIMEメッセージ
  to_addrs      TEXT[] NOT NULL DEFAULT '{}',
  subject       TEXT NOT NULL DEFAULT '',
  error         TEXT,
  retries       INTEGER NOT NULL DEFAULT 0,
  next_retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- mailbox_notification_prefs（通知設定）
CREATE TABLE mailbox_notification_prefs (
  id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id          UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  mailbox_id       UUID NOT NULL REFERENCES mailboxes(id) ON DELETE CASCADE,
  notify_enabled   BOOLEAN NOT NULL DEFAULT false,
  desktop_enabled  BOOLEAN NOT NULL DEFAULT false,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE(user_id, mailbox_id)
);

-- sessions（gorilla/sessions のDBストア用 or cookie-only）
-- MVP: cookie-only セッション（gorilla/sessions CookieStore）なのでテーブル不要
-- 将来的にはDBストアに移行可
```

---

## 認証・セッション設計

### フロー
1. `POST /api/login` → bcryptでパスワード検証 → gorilla/sessions でセッションCookie発行（HTTP-only, Secure, SameSite=Lax）
2. 全APIエンドポイントは `auth` middleware でセッション検証
3. CSRF: gorilla/csrf を使い、`X-CSRF-Token` ヘッダ検証（stateを変えるリクエストのみ）
4. レート制限: `POST /api/login` に対してIP単位で10req/min制限（sync.Mapベースのシンプルなトークンバケット）

### セッション内容
```go
type SessionData struct {
  UserID string // UUID文字列
}
```
Cookie名: `m-mail-session`、MaxAge: 86400 * 7（7日）

### パスワードハッシュ
- bcrypt cost=12

---

## API仕様（詳細）

### 共通
- Content-Type: `application/json`
- エラーレスポンス: `{"error": "message", "code": "ERROR_CODE"}`
- 認証エラー: 401、認可エラー: 403、バリデーション: 400

### 認証
```
POST /api/login
  Request:  {"email": "...", "password": "..."}
  Response: {"user": {"id": "...", "email": "..."}}

POST /api/logout
  Response: 204

GET /api/me
  Response: {"id": "...", "email": "..."}
```

### アカウント
```
GET /api/accounts
  Response: [{"id":"...","display_name":"...","imap_host":"...","username":"...","created_at":"..."}]

POST /api/accounts
  Request:  {
    "display_name": "Gmail",
    "imap_host": "imap.gmail.com", "imap_port": 993, "imap_tls": "tls",
    "smtp_host": "smtp.gmail.com", "smtp_port": 465, "smtp_tls": "tls",
    "username": "user@gmail.com", "password": "..."
  }
  Response: {"id": "...", ...} or 400 {"error": "IMAP connection failed"}

DELETE /api/accounts/:id
  Response: 204
```

### メールボックス
```
GET /api/accounts/:account_id/mailboxes
  Response: [{"id":"...","name":"INBOX","attributes":["\\HasNoChildren"],"unread_count":3}]
  ※ unread_count は IMAP STATUS コマンドで取得（リクエスト時に都度取得）
```

### メッセージ一覧
```
GET /api/mailboxes/:mailbox_id/messages
  Query: page=1, limit=50, q=<search_term>
  Response: {
    "messages": [{
      "uid": 123,
      "subject":"...",
      "from": [{"name":"...","address":"..."}],
      "date":"...",
      "flags":["\\Seen"],
      "size": 4096
    }],
    "total": 120
  }
  ※ has_attachments は ENVELOPE から取得不可のため一覧には含めない（本文取得時のみ判定）
```

**一覧取得の実装方針（大きなmailbox対応）:**

通常表示（q= なし）:
1. `SELECT <mailbox>` → `MESSAGES` 件数（total）を取得（SELECT応答に含まれる）
2. シーケンス番号で末尾から逆算してページ範囲を特定:
   - `last_seq = total - (page-1)*limit`
   - `first_seq = max(1, last_seq - limit + 1)`
3. `FETCH <first_seq>:<last_seq> (UID FLAGS RFC822.SIZE ENVELOPE)` を実行
4. 結果を新着順（降順）に並べてレスポンス

→ `UID SEARCH ALL` は不要。全UID取得なしで任意ページに直接アクセスできる。

検索（q= あり）:
1. `UID SEARCH SUBJECT "<q>"` または `UID SEARCH FROM "<q>"` でマッチするUID一覧を取得
2. UIDを降順ソートしてページ範囲を切り出す（total = マッチ件数）
3. 対象UIDに対して `UID FETCH <uid-set> (UID FLAGS RFC822.SIZE ENVELOPE)` を実行

→ 検索はIMAPサーバ側でフィルタするため全UID取得は不可避だが、FETCHは必要分のみ。

### メッセージ取得
```
GET /api/mailboxes/:mailbox_id/messages/:uid
  Response: {
    "uid": 123,
    "subject":"...", "from":[...], "to":[...], "cc":[...],
    "date":"...", "flags":[...],
    "body_text":"...",
    "body_html_sanitized":"...",   -- sanitize済みHTML（外部リソース除去済み）
    "attachments":[{"part_id":"1.2","filename":"...","mime_type":"...","size":1234}]
  }
  ※ IMAP UID FETCH BODYSTRUCTURE + BODY.PEEK[] で都度取得・解析

GET /api/mailboxes/:mailbox_id/messages/:uid/attachments/:part_id
  Response: IMAPから該当パートをストリーミングDL（BODY.PEEK[<part_id>]）
  ※ Content-Type は application/octet-stream を強制（sniff防止）
  ※ Content-Disposition: attachment を強制

GET /api/mailboxes/:mailbox_id/messages/:uid/inline/:cid
  Response: IMAPから cid に対応するパートをストリーミング配信
  ※ Content-Type は image/* のみ許可（他は404）
  ※ Content-Disposition: inline
  ※ HTMLサニタイズ後の <img src="cid:xxx"> を書き換えてこのエンドポイントに向ける
```

### フラグ操作
```
PATCH /api/mailboxes/:mailbox_id/messages/:uid/flags
  Request:  {"add": ["\\Seen"], "remove": ["\\Flagged"]}
  Response: {"flags": ["\\Seen"]}
  ※ IMAP UID STORE を同期的に実行して結果を返す
```

### 送信
```
POST /api/send
  Request:  {
    "account_id": "...",
    "to": ["to@example.com"],
    "cc": [],
    "bcc": [],
    "subject": "...",
    "body_text": "...",
    "body_html": "...",          -- optional
    "in_reply_to": "...",        -- optional, Message-ID ヘッダ値
    "references": "...",         -- optional
    "draft_mailbox_id": "...",   -- optional, 下書きがあれば送信後に削除
    "draft_uid": 456             -- optional, draft_mailbox_id と対で指定
  }
  Response: {"outbox_id": "...", "status": "pending"}

GET /api/outbox/:id
  Response: {"id":"...","status":"pending|sending|sent|failed","error":"...","retries":0}
```

### 下書き
```
POST /api/drafts
  Request:  {account_id, to, cc, bcc, subject, body_text, body_html, in_reply_to}
  Response: {"mailbox_id":"...","uid":456}
  ※ IMAP APPEND to Drafts フォルダ（\Draft フラグ付き）

PATCH /api/drafts/:mailbox_id/:uid
  Request:  {部分更新}
  Response: {"mailbox_id":"...","uid":789}
  ※ 旧UIDを STORE \Deleted + EXPUNGE → 新内容で APPEND（IMAPに上書きAPIなし）

DELETE /api/drafts/:mailbox_id/:uid
  Response: 204
  ※ IMAP UID STORE \Deleted + EXPUNGE
```

### 通知設定
```
GET /api/settings/notifications
  Response: [{"mailbox_id":"...","mailbox_name":"INBOX","notify_enabled":true,"desktop_enabled":false}]

PUT /api/settings/notifications/:mailbox_id
  Request:  {"notify_enabled": true, "desktop_enabled": true}
  Response: {"mailbox_id":"...","notify_enabled":true,"desktop_enabled":true}
```

### リアルタイム（SSE）
```
GET /api/events
  Accept: text/event-stream
  Events:
    event: mail.new
    data: {"account_id":"...","mailbox_id":"...","uid":123,"subject":"...","from":[...],"date":"..."}
    ※ IDLE で新着検知時に発火。notify_enabled=false のmailboxは送信しない

    event: unread.count
    data: {"mailbox_id":"...","unread_count":5}
    ※ 新着・フラグ変化後に IMAP STATUS で再取得して発火

    event: flags.updated
    data: {"mailbox_id":"...","uid":123,"flags":["\\Seen","\\Flagged"]}
    ※ PATCH flags 操作後に発火（フロントの一覧表示をリアルタイムに更新するため）

    event: sync.status
    data: {"account_id":"...","status":"idle|error","message":"..."}
    ※ 接続状態変化時に発火
```
サーバ側で `mailbox_notification_prefs` を参照し、`notify_enabled=false` の mailbox からの `mail.new` は送信しない（他イベントは常に送信）。

---

## IMAP同期設計（詳細）

### 接続管理（`internal/imap/client.go`）
- アカウントごとの接続構成:
  - **操作接続（1本）**: メール一覧取得・本文取得・フラグ操作・APPEND等に使用
    - IMAPは1接続で同時に複数コマンドを発行できないため、**`sync.Mutex` で排他制御**する
    - リクエスト処理中にロックを取得し、応答を受け取ったら解放
  - **IDLE接続（notify_enabled mailboxごとに1本）**: 新着監視専用
    - `notify_enabled=true` の mailbox が N 個あれば N 本の IDLE 接続を張る
    - 上限: アカウントあたり最大10本（それ以上は NOOP ポーリングにフォールバック）
- 接続失敗時: 初回1s → 2s → 4s → ... → 最大5分の指数バックオフ
- IDLE接続の keepalive: 28分ごとに DONE → IDLE 再発行（RFCのタイムアウト30分より前）

### 起動時の初期化
1. `LIST "" "*"` でフォルダ一覧取得 → `mailboxes` テーブルへ upsert（名前・attributes・UIDVALIDITY）
2. 通知設定で `notify_enabled=true` のメールボックスに対して IDLE ループを開始（上限10本）

### 通知設定変更時のIDLE接続更新
`PUT /api/settings/notifications/:mailbox_id` で設定が変わった場合:
- `notify_enabled` が `false → true` になった: `AccountManager.AddIDLEMailbox(accountID, mailboxID)` を呼び、新たに IDLE 接続を張る（上限10本に達していた場合は NOOP ポーリングに追加）
- `notify_enabled` が `true → false` になった: `AccountManager.RemoveIDLEMailbox(accountID, mailboxID)` を呼び、該当 IDLE 接続を終了

### 新着検知（IDLE）
- IDLE対応サーバ:
  - 新着 `EXISTS` → `UID FETCH <new_uid>:* (UID FLAGS ENVELOPE)` でヘッダを取得 → SSE `mail.new` 発火
  - `STATUS (UNSEEN)` で未読数を再取得 → SSE `unread.count` 発火
- IDLE非対応: 5分ごとに `STATUS (MESSAGES UNSEEN UIDNEXT)` → UIDNEXT変化があれば上記と同様に処理

### メール一覧取得（`GET /api/mailboxes/:id/messages` のリクエスト処理）

通常表示（q= なし）:
1. `SELECT <mailbox>` → MESSAGES件数(total)・UIDVALIDITY取得
2. UIDVALIDITY変化時は `mailboxes` テーブルを更新
3. シーケンス番号で範囲算出: `last_seq = total - (page-1)*limit`, `first_seq = max(1, last_seq-limit+1)`
4. `FETCH <first_seq>:<last_seq> (UID FLAGS RFC822.SIZE ENVELOPE)` を実行
5. 新着順（降順）に並べてレスポンス

検索（q= あり）:
1. `SELECT <mailbox>` → UIDVALIDITY確認
2. `UID SEARCH SUBJECT "<q>"` or `UID SEARCH FROM "<q>"` でマッチUID一覧取得
3. UIDを降順ソートしてページ範囲を切り出す
4. `UID FETCH <uid-set> (UID FLAGS RFC822.SIZE ENVELOPE)` を実行

### 本文取得（`GET /api/mailboxes/:id/messages/:uid` のリクエスト処理）
1. `UID FETCH <uid> (BODYSTRUCTURE BODY.PEEK[])` を実行（タイムアウト15秒）
2. MIME解析 → テキスト/HTMLパート分離 → HTML sanitize
3. レスポンスに含めて返す（DBには保存しない）

### 添付取得
- `UID FETCH <uid> (BODY.PEEK[<part_id>])` で対象パートのみ取得してストリーミング配信

---

## SMTP送信設計（詳細）

### outboxキュー処理
1. `POST /api/send` → MIMEメッセージ組み立て（`emersion/go-message` 使用）→ `outbox` テーブルへ `INSERT (status=pending)`
2. Worker goroutine が 10秒ごとに `SELECT ... WHERE status='pending' AND next_retry_at <= now()` をポーリング
3. SMTP送信:
   - 接続: TLS or STARTTLS（設定に応じて）
   - Auth: AUTH PLAIN（または LOGIN）
   - `MAIL FROM`, `RCPT TO`, `DATA`
4. 成功: `status='sent'` に更新 → Sent APPENDを非同期実行
5. 失敗: `status='failed'` or 次のリトライへ
   - リトライ間隔: `min(2^retries * 30s, 1時間)` (0→30s, 1→60s, 2→120s, ...)
   - 最大リトライ数: 5 → 超えたら `status='failed'`

### Sent APPEND
- `IMAP APPEND Sent \Seen {size}\r\n<raw_mime>`
- provider が自動的に Sent に保存する場合（Gmail等）でも重複するが、そのまま許容（MVPでは）
- APPEND失敗は無視（ログだけ残す）

---

## 通知設計（詳細）

### SSEブローカー（`internal/notify/sse.go`）
```go
type Broker struct {
  mu      sync.RWMutex
  clients map[string][]chan Event  // userID -> []channel
}
```
- クライアント接続時: userIDのチャネルを登録、切断時に削除
- イベント発火: `Broker.Publish(userID, event)` → 該当ユーザの全チャネルへ送信
- `mail.new` イベントは事前に通知設定を確認してから `Publish` を呼ぶ

### ブラウザ通知フロー
1. フロントが `Notification.requestPermission()` を呼ぶ（設定画面）
2. SSEで `mail.new` を受信したとき、通知設定（frontend側でもキャッシュ）に応じて `new Notification(...)` を作成

---

## セキュリティ設計（詳細）

### 認証情報暗号化（`internal/auth/crypto.go`）
- `AES-256-GCM` で `password` を暗号化
- 暗号化鍵: 環境変数 `APP_SECRET_KEY`（32バイト、hex or base64）
- nonce: 12バイトランダム生成、暗号文の先頭に付加して保存: `[12-byte nonce][ciphertext][16-byte tag]`

### HTMLサニタイズ（`internal/mime/sanitize.go`）
- bluemonday の `UGCPolicy()` をベースに以下を追加制限:
  - `<script>`, `<style>`, `<iframe>`, `<form>`, `<input>` を削除
  - `href` / `src` は `http`, `https`, `mailto`, `cid` のみ許可
  - `cid:` 参照のインライン画像は別途 `/api/mailboxes/:mailbox_id/messages/:uid/inline/:cid` エンドポイントで配信
  - `on*` イベントハンドラ属性を全削除

### 添付ファイル配信
- `Content-Type: application/octet-stream` を強制（sniff防止）
- `Content-Disposition: attachment; filename="..."` を強制
- ファイル名は RFC 2047 デコード後に sanitize（パス区切り文字を除去）

### ロギング
- メッセージ本文、メールアドレス、認証情報はログに出さない
- `slog` の `Group` で構造化ログ
- エラー時は `error` フィールドに文字列のみ

---

## UI設計（Gmailクローン詳細）

### ルーティング（React Router v6）
```
/                    → /inbox にリダイレクト
/inbox               → INBOX メッセージ一覧
/mailbox/:id         → 任意メールボックスの一覧
/mailbox/:id/:uid    → 一覧 + メッセージビュー（スプリット）※ uid は IMAP UID
/settings            → アカウント・通知設定
/settings/accounts   → アカウント管理
```

### コンポーネント構成
```
<AppShell>
  <TopBar>          検索バー、ユーザメニュー（アカウント切替）
  <Sidebar>         メールボックスリスト、未読バッジ、Composeボタン
  <Main>
    <MessageList>   件名/差出人/日付/フラグ、ページング（スニペットなし）
    <MessageView>   本文、添付一覧、返信/転送ボタン
  <ComposeModal>    To/Cc/Bcc/Subject/本文（テキスト）、下書き自動保存、送信
```

### 状態管理方針
- サーバ状態: TanStack Query でキャッシュ（mailboxes, messages, message detail）
- UI状態: React Context（選択中mailbox, 選択中message, compose open/close）
- SSE: カスタム hook `useSSE()` で EventSource を管理し、新着イベントで Query を invalidate

### 通知トースト
- 新着メール: 右下トースト（差出人 + 件名冒頭）、3秒で自動消滅
- 未読バッジ: Sidebar のメールボックス名の横に `(N)`

---

## 非機能要件

### パフォーマンス
- メッセージ一覧: IMAP直接取得（ENVELOPE）。IMAPの応答速度に依存（数百ms程度）
- 本文: リクエスト時に都度 IMAP fetch（キャッシュなし）
- 添付: IMAPから対象パートのみストリーミング転送
- 操作接続は使い回し（リクエストのたびに再接続しない）

### 信頼性
- outboxキューは送信成功まで消えない
- IMAP操作接続は mutex で排他制御し、同時リクエストによるコマンド混線を防ぐ
- DB接続: pgx の pool（MaxConns=5 デフォルト）

### 監視（最低限）
- `GET /healthz` → DB接続確認
- slog で以下をログ:
  - 各リクエスト（method, path, status, duration）
  - IMAP同期開始/完了/エラー
  - SMTP送信成功/失敗

---

## 環境変数（`.env.example`）
```
DATABASE_URL=postgres://mmail:mmail@localhost:5432/mmail?sslmode=disable
APP_SECRET_KEY=<32バイトhex>        # 認証情報暗号化鍵
SESSION_AUTH_KEY=<64バイトhex>      # gorilla/sessions認証鍵
SESSION_ENC_KEY=<32バイトhex>       # gorilla/sessions暗号化鍵（optional）
LISTEN_ADDR=:8080
LOG_LEVEL=info
```

---

## マイルストーン
1. **scaffold**: リポジトリ骨格・dev環境（docker-compose + Makefile）
2. **db + auth**: DBスキーマ・マイグレーション・ログイン/セッション/CSRF
3. **account**: アカウント追加API + IMAP接続検証
4. **imap-sync**: IMAP同期エンジン（初回・増分・IDLE）
5. **message-api**: メッセージ一覧/取得/フラグAPI（IMAP直接取得）
6. **smtp**: outbox + SMTP送信 + Sent APPEND
7. **ui-shell**: GmailクローンUI骨格（ルーティング・レイアウト・一覧・閲覧・compose）
8. **realtime**: SSEブローカー + 通知設定
9. **security**: サニタイズ・添付配信・ログ整備
10. **test + deploy**: テスト・Docker化・ヘルスチェック
