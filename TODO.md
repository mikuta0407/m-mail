# TODO (m-mail)

## 着手順（依存関係順）
1. scaffold-repo
2. db-schema → auth-session → api-contract
3. account-onboarding
4. imap-core → sync-engine → message-fetch → flags-actions → realtime-events
5. smtp-outbox → sent-append
6. gmail-ui-shell → mailbox-notifications
7. security-hardening
8. testing → deployment

---

## タスク一覧

| id | status | title | depends_on |
|----|--------|-------|-----------|
| decide-stack | done | Decide tech stack | - |
| scaffold-repo | pending | Scaffold repo | decide-stack |
| db-schema | pending | Define DB schema | scaffold-repo |
| auth-session | pending | Implement auth/session | scaffold-repo, db-schema |
| api-contract | pending | API contract (types/routes) | scaffold-repo |
| account-onboarding | pending | Account onboarding | auth-session, db-schema |
| imap-core | pending | IMAP connector | account-onboarding |
| sync-engine | pending | Sync engine | imap-core |
| message-fetch | pending | Message fetch/view | sync-engine |
| flags-actions | pending | Flags/actions | sync-engine |
| realtime-events | pending | Realtime SSE | sync-engine |
| smtp-outbox | pending | SMTP outbox | account-onboarding |
| sent-append | pending | Sent folder handling | smtp-outbox, imap-core |
| gmail-ui-shell | pending | Gmail-like UI shell | api-contract |
| mailbox-notifications | pending | Mailbox-specific notifications | db-schema, realtime-events, gmail-ui-shell |
| security-hardening | pending | Security hardening | message-fetch |
| testing | pending | Testing strategy | gmail-ui-shell, mailbox-notifications |
| deployment | pending | Deployment baseline | testing |

---

## 各タスク詳細

### scaffold-repo
**目標**: 開発環境が `make dev` 一発で起動できる状態にする

- [ ] `go mod init github.com/mikuta0407/m-mail` 実行
- [ ] ディレクトリ構造を作成（cmd/api, cmd/worker, internal/..., apps/web, db/migrations）
- [ ] `cmd/api/main.go`: chi + `:8080` でリッスンする最小HTTPサーバ（`GET /healthz` → 200）
- [ ] `cmd/worker/main.go`: stub（log + sleep ループ）
- [ ] `apps/web`: `npm create vite@latest . -- --template react-ts` でReact+TS初期化
  - [ ] TanStack Query, Tailwind CSS, Radix UI, React Hook Form を `npm install`
  - [ ] `vite.config.ts` に `server.proxy` 設定（`/api` → `http://localhost:8080`）
- [ ] `docker-compose.yml`: PostgreSQL 16 コンテナ（port 5432, volume）
- [ ] `Makefile`:
  - `make dev-db`: docker-compose up
  - `make dev-api`: `go run ./cmd/api`
  - `make dev-web`: `cd apps/web && npm run dev`
  - `make migrate`: goose up
  - `make test`: `go test ./...`
- [ ] `.env.example` を作成（plan.md の環境変数セクション参照）
- [ ] `.gitignore` に `.env`, `data/`, `apps/web/node_modules/`, `apps/web/dist/` を追加

**完了条件**: `make dev-db` → `make dev-api` で `curl localhost:8080/healthz` が 200 を返す

---

### db-schema
**目標**: goose でマイグレーションを管理し、テーブルが作成できる状態にする

- [ ] `go get github.com/pressly/goose/v3`
- [ ] `db/migrations/00001_init.sql` を作成（以下5テーブル）
  - users, accounts, mailboxes, outbox, mailbox_notification_prefs
  - ※ messages / attachments テーブルは作らない（キャッシュしない方針）
- [ ] `make migrate` で `goose up` が通ることを確認
- [ ] `make migrate-down` で `goose down` が通ることを確認
- [ ] `internal/storage/db/` に pgx pool を初期化する `New(connStr string) (*DB, error)` を実装
- [ ] `GET /healthz` ハンドラで DB への `SELECT 1` を確認してから 200 を返すように更新

**完了条件**: `make migrate` が成功し、psql で全テーブルが確認できる

---

### auth-session
**目標**: ログイン・ログアウト・認証middleware が動作する

- [ ] `go get github.com/gorilla/sessions github.com/gorilla/csrf golang.org/x/crypto`
- [ ] `internal/auth/session.go`:
  - `SessionStore` を `gorilla/sessions.CookieStore` で実装（鍵は環境変数 `SESSION_AUTH_KEY` から読む）
  - `GetUserID(r)`, `SetUserID(w, r, userID)`, `Clear(w, r)` 関数
- [ ] `internal/auth/crypto.go`:
  - `EncryptSecret(plaintext []byte) ([]byte, error)` — AES-256-GCM
  - `DecryptSecret(ciphertext []byte) ([]byte, error)` — AES-256-GCM
  - 鍵は環境変数 `APP_SECRET_KEY` から読む（32バイトhex or base64）
- [ ] `internal/storage/db/users.go`:
  - `CreateUser(ctx, email, passwordHash string) (User, error)`
  - `GetUserByEmail(ctx, email string) (User, error)`
- [ ] `internal/api/handler/auth.go`:
  - `POST /api/login`: email/password受取 → bcrypt検証 → セッション発行 → `{"user":...}`
  - `POST /api/logout`: セッション削除 → 204
  - `GET /api/me`: セッションからuserID取得 → ユーザ情報返却
- [ ] `internal/api/middleware/auth.go`: セッションなければ401を返す middleware
- [ ] `internal/api/middleware/ratelimit.go`: `/api/login` に対してIP単位 10req/min 制限
- [ ] gorilla/csrf を chi に組み込み（stateを変えるメソッドに適用）
- [ ] ユーザ作成の一時エンドポイント `POST /api/register`（MVP用、後で削除）

**完了条件**: `POST /api/login` でセッションCookieが発行され、`GET /api/me` が200を返す。無効セッションで401が返る

---

### api-contract
**目標**: フロントが参照できる型定義と全ルーティング骨格を揃える

- [ ] `internal/api/routes.go` に全エンドポイントをstubで登録（chi.Router）
  - 認証不要: `/api/login`, `/api/logout`
  - 認証必要グループ: 上記以外の全 `/api/...`
- [ ] `internal/api/handler/` の各ファイルに stub ハンドラ（`w.WriteHeader(501)` など）を追加
- [ ] `apps/web/src/api/` にTypeScriptの型定義ファイルを作成
  - `types.ts`: `User`, `Account`, `Mailbox`, `Message`, `MessageDetail`, `Attachment`, `OutboxItem`, `NotificationPref`
  - `client.ts`: `fetch` ラッパー（CSRFトークンをヘッダに付与、401時にログインページへリダイレクト）
  - `accounts.ts`, `mailboxes.ts`, `messages.ts`, `send.ts`, `settings.ts`: 各API関数

**完了条件**: `go build ./...` が通る。TSの型定義が揃っており `npm run build` がエラーなし

---

### account-onboarding
**目標**: UI/APIでIMAPアカウントを追加・一覧・削除できる

**Backend**:
- [ ] `internal/storage/db/accounts.go`:
  - `CreateAccount(ctx, userID string, params AccountParams) (Account, error)`
  - `ListAccounts(ctx, userID string) ([]Account, error)`
  - `DeleteAccount(ctx, userID, accountID string) error`
  - `GetAccount(ctx, userID, accountID string) (Account, error)` （内部用）
  - `GetAccountWithSecret(ctx, accountID string) (AccountWithSecret, error)` （worker用）
- [ ] `internal/api/handler/accounts.go`: CRUD ハンドラ実装
- [ ] アカウント追加時の IMAP接続テスト:
  - `internal/imap/client.go` に `TestConnection(host, port, tls, user, pass string) error` を実装
  - `go-imap` でログイン → LOGOUTして接続確認
  - エラーは `{"error": "IMAP connection failed: ..."}` で400返却

**Frontend**:
- [ ] `apps/web/src/pages/settings/AccountsPage.tsx`:
  - アカウント一覧表示（display_name, username, imap_host）
  - 「アカウント追加」ボタン → `AccountAddModal` を開く
  - 削除ボタン（確認ダイアログ付き）
- [ ] `AccountAddModal.tsx`:
  - フォーム: display_name, imap_host/port/tls, smtp_host/port/tls, username, password
  - TLS選択: ドロップダウン（tls / starttls / none）
  - 送信 → `POST /api/accounts` → エラーはフォーム上に表示

**完了条件**: GmailやIMAPサーバに接続するアカウントを追加でき、接続失敗時はエラーが表示される

---

### imap-core
**目標**: 安定したIMAP接続管理ができる

- [ ] `internal/imap/client.go`:
  - `Client` struct: `go-imap v2` の `client.Client` をラップ
  - `Client` が持つフィールド: `conn`, `mu sync.Mutex`（操作接続用排他ロック）
  - `Connect(host, port string, tlsMode string, user, pass string) (*Client, error)`
    - `tls`: `tls.Dial` で接続
    - `starttls`: plain接続後 `STARTTLS`
    - `none`: plain接続（ローカル開発用）
  - `Do(ctx, fn func(*imapclient.Client) error) error`: mu.Lock → fn実行 → mu.Unlock のヘルパー
    - 全IMAP操作はこれを経由する（同時リクエストによるコマンド混線防止）
  - `Reconnect()`: 切断検知時に指数バックオフで再接続
  - `Close()`
- [ ] `internal/imap/mailboxes.go`:
  - `ListMailboxes(ctx, client *Client) ([]MailboxInfo, error)` — `LIST "" "*"`
  - `SelectMailbox(ctx, client *Client, name string) (*MailboxStatus, error)` — SELECT + UIDVALIDITY/UIDNEXT取得
- [ ] アカウントあたりの接続構成:
  - 操作接続: 1本（`Client` + mutex）
  - IDLE接続: `notify_enabled=true` の mailbox ごとに1本、上限10本

**完了条件**: テスト用メールサーバ（または実際のIMAP）に接続してフォルダ一覧が取得できる

---

### sync-engine
**目標**: 起動時にフォルダ一覧を取得し、IDLE/NOOPで新着を検知してSSEイベントを発火できる

- [ ] `internal/imap/sync.go`:
  - `InitMailboxes(ctx, client, accountID string) error`
    1. `LIST "" "*"` でフォルダ一覧取得
    2. `SELECT <mailbox>` で UIDVALIDITY を取得
    3. `mailboxes` テーブルへ upsert（名前・attributes・UIDVALIDITY）
- [ ] `internal/imap/idle.go`:
  - `IDLELoop(ctx, idleClient, opClient *Client, mailbox Mailbox, broker *notify.Broker) error`
  - idleClient は IDLE専用接続（mutex不要、このgoroutineだけが使う）
  - opClient は新着fetch時に使う操作接続（`Do()` 経由で mutex ロック）
  - IDLE対応:
    - 新着 `EXISTS` → opClient.Do() で `UID FETCH <new_uid>:* (UID FLAGS ENVELOPE)` → `broker.PublishMailNew(...)`
    - opClient.Do() で `STATUS (UNSEEN)` → `broker.Publish(unread.count)`
  - IDLE非対応: 5分ごとに opClient.Do() で `STATUS (MESSAGES UNSEEN UIDNEXT)` → UIDNEXT変化時に同様処理
  - 28分ごとに DONE+IDLE で keepalive
- [ ] `internal/storage/db/mailboxes.go`:
  - `UpsertMailbox(ctx, accountID string, info MailboxInfo) (Mailbox, error)`
  - `UpdateUIDValidity(ctx, mailboxID string, uidValidity int64) error`
  - `ListMailboxes(ctx, accountID string) ([]Mailbox, error)`
- [ ] `internal/imap/manager.go`:
  - `AccountManager` struct: アカウントIDごとに `opClient`, `idleClients map[mailboxID]*Client`, `cancelFuncs map[mailboxID]context.CancelFunc` を管理
  - `StartAccount(ctx, account)`: `InitMailboxes` → notify_enabled mailbox（上限10本）分だけ `IDLELoop` goroutine 起動
  - `StopAccount(accountID)`: 全接続をクローズしてgoroutineをキャンセル
  - `AddAccount(ctx, account)`: `StartAccount` を呼ぶ（アカウント追加時にAPIハンドラから呼ばれる）
  - `AddIDLEMailbox(ctx, accountID, mailboxID string) error`: 新規IDLE接続を張って `IDLELoop` goroutine 起動（上限10本超の場合はNOOPポーリングリストに追加）
  - `RemoveIDLEMailbox(accountID, mailboxID string)`: 該当mailboxのIDLE接続をクローズ・goroutineキャンセル
- [ ] Workerのメインループ（`cmd/api/main.go` から goroutine で起動）:
  - 全アカウントを取得 → `AccountManager.StartAccount` で起動

**完了条件**: アカウント追加後、DBの `mailboxes` テーブルにフォルダ一覧が入る。新着メールが届いたらSSE `mail.new` が発火する

---

### message-fetch
**目標**: メッセージ一覧・本文・添付をIMAP直接取得で返せる

- [ ] `internal/imap/fetch.go`:
  - `FetchHeaders(ctx, client *Client, mailboxName string, page, limit int, query string) ([]MessageHeader, int, error)`
    - `client.Do()` 経由で実行（操作接続のmutexロック）
    - `has_attachments` はENVELOPEから取得不可のため `MessageHeader` に含めない
    - **通常表示（query=""）**:
      1. `SELECT <mailbox>` → `MESSAGES` 件数(total)取得
      2. `last_seq = total - (page-1)*limit`, `first_seq = max(1, last_seq-limit+1)` を算出
      3. `FETCH <first_seq>:<last_seq> (UID FLAGS RFC822.SIZE ENVELOPE)` 実行
      4. 結果を新着順（降順）にソートして返す
    - **検索（query!=""）**:
      1. `SELECT <mailbox>`
      2. `UID SEARCH SUBJECT "<query>"` or `UID SEARCH FROM "<query>"` でUID一覧取得
      3. UIDを降順ソート、total=マッチ件数、ページ範囲のUIDを切り出す
      4. `UID FETCH <uid-set> (UID FLAGS RFC822.SIZE ENVELOPE)` 実行
  - `FetchBody(ctx, client *Client, mailboxName string, uid uint32) ([]byte, error)`
    - `client.Do()` 経由。`UID FETCH <uid> BODY.PEEK[]`（タイムアウト15秒）
  - `FetchPart(ctx, client *Client, mailboxName string, uid uint32, partID string) (io.Reader, error)`
    - `client.Do()` 経由。`UID FETCH <uid> BODY.PEEK[<partID>]` → ストリーミング
  - `FetchBodyStructure(ctx, client *Client, mailboxName string, uid uint32) ([]PartInfo, error)`
    - `client.Do()` 経由。`UID FETCH <uid> (BODYSTRUCTURE)` → 添付パート一覧
- [ ] `internal/mime/parse.go`:
  - `ParseMIME(raw []byte) (*ParsedMessage, error)`
  - `ParsedMessage`: `TextPart string`, `HTMLPart string`, `Attachments []AttachmentPart`
  - `go-message` を使ってマルチパート再帰解析
- [ ] `internal/mime/sanitize.go`:
  - `SanitizeHTML(html string) string` — bluemondayでサニタイズ
- [ ] `internal/api/handler/messages.go`:
  - `GET /api/mailboxes/:id/messages`: `FetchHeaders` を呼びレスポンス返却
  - `GET /api/mailboxes/:id/messages/:uid`: `FetchBody` → `ParseMIME` → `SanitizeHTML` → レスポンス返却
    - レスポンスに `has_attachments` を含める（BODYSTRUCTUREで判定）
  - `GET /api/mailboxes/:id/messages/:uid/attachments/:part_id`: `FetchPart` → ストリーミングDL
    - `Content-Type: application/octet-stream` 強制
    - `Content-Disposition: attachment` 強制
  - `GET /api/mailboxes/:id/messages/:uid/inline/:cid`: `FetchPart` で cid に対応するパートを返却
    - Content-Type は image/* のみ許可（それ以外は404）

**完了条件**: メール一覧・本文・添付DLがすべてDBなしでIMAP直接取得で動作する

---

### flags-actions
**目標**: 既読/未読・スター操作がIMAP側に同期的に反映される

- [ ] `internal/imap/flags.go`:
  - `StoreFlags(ctx, client *Client, mailboxName string, uid uint32, add, remove []string) ([]string, error)`
    - `client.Do()` 経由。`SELECT <mailbox>` → `UID STORE <uid> +FLAGS <add>` / `-FLAGS <remove>`
    - 更新後の flags を `UID FETCH <uid> (FLAGS)` で取得して返す
- [ ] `internal/api/handler/messages.go` に追加:
  - `PATCH /api/mailboxes/:id/messages/:uid/flags`: `StoreFlags` を同期的に実行 → 結果の flags を返す
  - フラグ変化後に `STATUS (UNSEEN)` で未読数再取得 → SSE `unread.count` 発火

**完了条件**: UI上で既読にすると IMAP側（別クライアントで確認）でも既読になる

---

### realtime-events
**目標**: SSEで新着・未読数・同期状態をフロントに配信できる

- [ ] `internal/notify/sse.go`:
  - `Broker` struct（plan.md参照）
  - `ServeHTTP(w, r)`: SSEエンドポイント、接続管理
  - `Publish(userID string, event Event)`
  - `Event` struct: `Type string`, `Data interface{}`
- [ ] 全SSEイベントの実装:
  - `mail.new`: sync-engine の新着コールバックから発火（通知設定フィルタ付き）
  - `unread.count`: フラグ更新・新着後に発火
  - `flags.updated`: フラグ操作後に発火（`{"mailbox_id":"...","uid":123,"flags":[...]}` ）
  - `sync.status`: IDLELoop の状態変化時に発火
- [ ] `GET /api/events` ハンドラで `Broker.ServeHTTP` を呼ぶ
- [ ] フロント `apps/web/src/hooks/useSSE.ts`:
  - `EventSource` を管理し、イベント種別ごとにコールバックを呼ぶ
  - 切断時に自動再接続（3秒後）
  - `mail.new` → TanStack Query の messages キャッシュを invalidate + toast表示
  - `unread.count` → mailboxes キャッシュを invalidate

**完了条件**: 別クライアントからメールを送ると、ブラウザにトーストが表示され未読バッジが増える

---

### smtp-outbox
**目標**: メール送信がキューイングされ、SMTPで送信される

- [ ] `internal/smtp/sender.go`:
  - `Send(ctx, accountID string, to []string, mimeRaw []byte) error`
  - TLS/STARTTLS/noneに対応した接続
  - `net/smtp` パッケージ使用（またはサードパーティ）
- [ ] `internal/smtp/outbox.go`:
  - `Worker` struct: 10秒ごとに `outbox` テーブルをポーリング
  - `ProcessPending(ctx) error`: `pending` かつ `next_retry_at <= now()` を取得して送信
  - 指数バックオフリトライ（計画参照）
  - `status='sending'` を SELECT FOR UPDATEで取得（並列実行時の二重送信防止）
- [ ] `internal/storage/db/outbox.go`:
  - `CreateOutboxItem(ctx, accountID string, mimeRaw []byte, toAddrs []string, subject string) (OutboxItem, error)`
  - `GetPendingItems(ctx) ([]OutboxItem, error)` — FOR UPDATE SKIP LOCKED
  - `MarkSent(ctx, id string) error`
  - `MarkFailed(ctx, id string, errMsg string) error`
  - `ScheduleRetry(ctx, id string, retries int, nextRetry time.Time) error`
- [ ] `internal/api/handler/send.go`:
  - `POST /api/send`: MIME組み立て（`go-message` 使用） → outbox INSERT → `{"outbox_id":"...","status":"pending"}`
  - MIME組み立て: From/To/Cc/Bcc/Subject/Date/Message-ID ヘッダ + text/plain (+ text/html if provided)
  - `draft_mailbox_id` + `draft_uid` が指定されていれば送信後に IMAP UID STORE \Deleted + EXPUNGE
  - `GET /api/outbox/:id`: ステータス確認

**完了条件**: `POST /api/send` が成功し、受信側でメールが届く

---

### sent-append
**目標**: 送信成功後にSentフォルダへメッセージが追加される

- [ ] `internal/imap/append.go`:
  - `AppendToSent(ctx, client, sentMailboxName string, flags []string, date time.Time, mimeRaw []byte) error`
  - `UID APPEND Sent (\Seen) {size}\r\n<mime>` 実行
- [ ] outbox Worker の `MarkSent` 後に `AppendToSent` を非同期実行（失敗はログのみ）
- [ ] Sentフォルダ名の検出: `mailboxes` テーブルの `attributes` に `\Sent` を含む行を探す。なければ "Sent" で試みる

**完了条件**: 送信後にIMAPクライアントのSentフォルダでメールが確認できる

---

### gmail-ui-shell
**目標**: GmailクローンのUI全体が動作する（一覧→閲覧→compose→送信）

- [ ] `apps/web/src/components/layout/AppShell.tsx`: 全体レイアウト（Sidebar + Main）
- [ ] `apps/web/src/components/layout/Sidebar.tsx`:
  - TanStack QueryでMailbox一覧取得 → リスト表示
  - 未読数バッジ（`(N)` 表示）
  - クリックでルート変更
  - Composeボタン → ComposeModal を開く
- [ ] `apps/web/src/components/layout/TopBar.tsx`:
  - 検索バー（入力→`?q=` クエリでメッセージ一覧を再fetch）
  - ユーザメニュー（ログアウト）
- [ ] `apps/web/src/components/mailbox/MessageList.tsx`:
  - ページングでメッセージ一覧表示（page=1, limit=50）
  - 件名/差出人/日付/フラグアイコン（スニペットはENVELOPEに含まれないため非表示）
  - クリックで MessageView を開く（URLも変わる）
  - 未読は太字
- [ ] `apps/web/src/components/message/MessageView.tsx`:
  - `GET /api/mailboxes/:id/messages/:uid` で本文取得
  - HTMLはsanitize済みのものを `dangerouslySetInnerHTML` で表示（すでにサーバサイドでsanitize済み）
  - 添付ファイル一覧 → DLリンク（`/api/mailboxes/:id/messages/:uid/attachments/:part_id`）
  - 返信/転送ボタン → ComposeModal を返信モードで開く
  - 開封時に自動で `PATCH /api/mailboxes/:id/messages/:uid/flags` で `\Seen` 追加
- [ ] `apps/web/src/components/compose/ComposeModal.tsx`:
  - To/Cc/Bcc/Subject/本文（textarea）
  - 30秒ごとに下書き自動保存（`PATCH /api/drafts/:mailbox_id/:uid`）
  - 保存成功時に返ってきた新しい uid をstateで保持（IMAP APPENDのたびにUIDが変わるため）
  - 送信ボタン → `POST /api/send` → 成功トースト
  - 閉じる時に未保存なら確認ダイアログ
- [ ] `apps/web/src/pages/`: Login, Inbox, Mailbox, Settings ページ
- [ ] React Router v6 でルーティング設定（plan.md参照）

**完了条件**: 一連のフロー（ログイン → 一覧 → 閲覧 → 返信送信）がUIで完結する

---

### mailbox-notifications
**目標**: 特定メールボックスだけ通知をON/OFFできる

- [ ] `internal/storage/db/notifications.go`:
  - `GetNotificationPrefs(ctx, userID string) ([]NotificationPref, error)`
  - `UpsertNotificationPref(ctx, userID, mailboxID string, notify, desktop bool) error`
- [ ] `internal/api/handler/settings.go`:
  - `GET /api/settings/notifications`
  - `PUT /api/settings/notifications/:mailbox_id`
- [ ] SSEブローカーの `mail.new` フィルタ:
  - `notify.Broker.PublishMailNew(userID, mailboxID string, event Event)`: DBの通知設定を確認して `notify_enabled=true` のみ配信
  - （パフォーマンス: 通知設定をメモリキャッシュに持つ。設定変更時にキャッシュ更新）
- [ ] `internal/api/handler/settings.go` の `PUT /api/settings/notifications/:mailbox_id` に追加:
  - DB更新後に `AccountManager.AddIDLEMailbox` または `RemoveIDLEMailbox` を呼ぶ
  - `notify_enabled: false→true` → `AddIDLEMailbox`
  - `notify_enabled: true→false` → `RemoveIDLEMailbox`
- [ ] フロント `apps/web/src/pages/settings/NotificationsPage.tsx`:
  - メールボックス一覧 + トグル（アプリ内通知 / デスクトップ通知）
  - デスクトップ通知トグルON時に `Notification.requestPermission()` を呼ぶ
- [ ] フロント `useSSE.ts` に `mail.new` ハンドラ:
  - アプリ内トースト（常時）
  - `desktop_enabled=true` かつ権限あり → `new Notification(subject, {body: "新着メールがあります"})`

**完了条件**: INBOX通知ONのみにした場合、INBOXへの新着だけトーストが表示され、他フォルダは無視される

---

### security-hardening
**目標**: OWASP top10相当の対策が揃っている

- [ ] HTMLサニタイズの徹底確認（bluemonday policy のテストケース作成）:
  - `<script>`, `onerror=`, `javascript:` href, `data:` href が除去されることを確認
  - `<img src="http://tracker.example.com">` が除去されることを確認
- [ ] 添付ファイル配信:
  - Content-Type を `application/octet-stream` に強制、または許可リスト（`image/png`, `image/jpeg`, `application/pdf`等）のみ元のContent-Typeを使用
  - `X-Content-Type-Options: nosniff` ヘッダを付与
  - `Content-Disposition: attachment` を強制
- [ ] シークレット暗号化のユニットテスト（encrypt/decryptのラウンドトリップ）
- [ ] ログから機密情報が漏れないことの確認:
  - slog の出力にメールアドレス・本文・パスワードが含まれないことを手動確認
- [ ] セッションCookieの属性確認: `HttpOnly=true`, `Secure=true`（本番では）, `SameSite=Lax`
- [ ] SQLインジェクション: pgx プレースホルダ使用のコードレビュー（文字列結合がないことを確認）
- [ ] CORS設定: `Access-Control-Allow-Origin` をフロントのオリジンのみに限定（dev: localhost:5173, prod: 本番ドメイン）

**完了条件**: 上記チェックリストが全て通過する

---

### testing
**目標**: 主要フローが自動テストでカバーされている

- [ ] `internal/mime/parse_test.go`: MIMEパース（text/plain, multipart/mixed, base64添付）
- [ ] `internal/mime/sanitize_test.go`: HTMLサニタイズ（XSSパターンが除去される）
- [ ] `internal/auth/crypto_test.go`: AES-GCM encrypt/decrypt ラウンドトリップ
- [ ] `internal/storage/db/` の統合テスト（testcontainers-go or test用DB）:
  - ユーザ作成・取得
  - アカウント作成・取得（暗号化パスワードのラウンドトリップ含む）
  - outboxキュー操作（pending取得・MarkSent・ScheduleRetry）
- [ ] `internal/api/handler/` のHTTPハンドラテスト（`httptest.NewRecorder` を使用）:
  - ログイン・ログアウト
  - 認証middlewareが401を返すことの確認
  - メッセージ一覧（DBモックまたはテストDB使用）
- [ ] E2Eスモークテスト（手動手順書でも可）:
  - アカウント追加 → IMAP同期 → メール閲覧 → 返信送信 → Sent確認

**完了条件**: `make test` が通る。主要なユニットテストがある

---

### deployment
**目標**: Docker一発で全コンポーネントが起動できる

- [ ] `Dockerfile.api`: マルチステージビルド（builder: go build → runner: scratch/distroless）
- [ ] `docker-compose.yml` に api サービスを追加（postgres との depends_on設定）
- [ ] 環境変数のバリデーション: 起動時に必須変数（DATABASE_URL, APP_SECRET_KEY等）がなければエラーで即終了
- [ ] `GET /healthz`: DBへの `SELECT 1` + IMAP workerの状態を確認して `{"status":"ok"}` or 503
- [ ] `apps/web/`: `npm run build` → `dist/` を API サーバの静的ファイルとして配信（chi.FileServer）
- [ ] `Dockerfile.web`: Node でビルド → 静的ファイルを api イメージに COPY するか、nginx で別配信（どちらか決定）
- [ ] README.md に起動手順を記載（`docker compose up` だけで動くこと）

**完了条件**: `docker compose up` でブラウザからアクセスして全機能が使えること
