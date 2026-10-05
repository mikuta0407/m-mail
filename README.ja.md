# m-mail

GmailライクなUIを備えた、セルフホスト型のWeb IMAP/SMTPメールクライアントです。

このリポジトリは単なる雛形ではありません。Go API、SQLiteストレージ、IMAP/SMTP連携、埋め込みReactフロントエンド、Dockerパッケージングまで動作する実装が入っています。現時点では本番運用前段階です。完了までの残タスクは [TODO.md](TODO.md) を参照してください。

## 現在の状態

2026-06-18 時点:

- `make test` が通ります。
- `cd apps/web && npm run build` によるフロントエンド本番ビルドが通ります。
- フロントエンドを `static/dist` に埋め込んだ単一バイナリとしてアプリをビルドできます。
- MVPのコア機能は実装済みですが、プロバイダ実機スモークテストと本番向けハードニングは残っています。

## 実装済み機能

- Cookieセッション認証、CSRF保護、ログインレート制限
- ログインユーザー作成用の登録エンドポイント
- 複数アカウントのIMAP/SMTP CRUDと接続テスト
- 埋め込みgooseマイグレーション付きSQLite
- AES-256-GCMによるIMAP/SMTPシークレット暗号化
- IMAPメールボックス検出と未読数キャッシュ
- メッセージ一覧、詳細、フラグ更新、既読化、フォルダ同期
- 日付/差出人/件名によるサーバー側ソート
- 単一メールボックスまたはアカウント横断IMAP検索
- ソースメールボックス条件、AND/OR条件、IMAP移動を使った自動メールフィルタ
- bluemondayによるHTMLメールサニタイズ
- 安全なコンテンツヘッダ付き添付ファイルダウンロード
- 生 `.eml` ダウンロードとメッセージソース表示
- リトライとSentフォルダbest-effort追記を備えたSMTP outbox worker
- IMAP APPENDによる下書き作成/更新/削除
- 返信/全員返信/転送、CC/BCC、デフォルト署名
- SSEベースの新着、未読数、フラグ、同期状態更新
- フォルダ単位通知設定と任意のデスクトップ通知
- サイドバー、メールボックスツリー、3つのレイアウト、ダーク/システムテーマ、検索、アカウント設定、署名、フィルタ、コンテキストメニュー、D&D移動、複数選択移動を含むReact UI
- 永続SQLiteデータ付きDockerイメージと `docker compose` 構成

## まだ未対応の領域

- `/api/register` はセルフサービスでユーザー登録できます。インターネット公開時は、より厳密な管理者/招待フローへの置き換えを検討してください。
- 外部IMAP/SMTPプロバイダ互換性のスモークテストはまだ不十分です。
- セキュリティと運用面のハードニングは未完了です。

## クイックスタート

### 1. `.env` を作成

```sh
cp .env.example .env
```

`.env` を編集してプレースホルダ鍵を置き換えます。

```sh
openssl rand -hex 32   # APP_SECRET_KEY
openssl rand -hex 64   # SESSION_AUTH_KEY
openssl rand -hex 32   # SESSION_ENC_KEY (任意)
```

### 2. Dockerで起動

```sh
docker compose up -d
```

`http://localhost:8080` を開いてください。compose ファイルはポートを `127.0.0.1` にのみ公開します。他の端末から使う場合は HTTPS のリバースプロキシを前段に置いてください(全インターフェースに平文 HTTP で公開するなら、マッピングを `8080:8080` に変更します)。

### 3. ユーザーを作成

登録エンドポイントでログインユーザーを作成できます。同一メールアドレスの重複登録は `409 EMAIL_TAKEN` になります。

```sh
curl -s -X POST http://localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"yourpassword"}'
```

最初のユーザーは常に登録でき、**管理者**になります。それ以降のセルフ登録はデフォルトで許可されており、管理者が **Settings → Administration** で停止/再開できます。`ALLOW_REGISTRATION` 環境変数で固定することもできます。

> **注意:** 新しいインスタンスをインターネットに公開する前に、最初の(管理者)ユーザーを登録してください。それまでは到達できる誰でも管理者になれます。

## 開発

### 前提

- Go 1.26+
- Node.js 22+

### セットアップ

```sh
cp .env.example .env
cd apps/web && npm install && cd ../..
```

APIサーバー起動:

```sh
make dev-api
```

別ターミナルでViteフロントエンド起動:

```sh
make dev-web
```

`http://localhost:5173` を開いてください。Viteは `/api` を `http://localhost:8080` にプロキシします。

### ビルド

```sh
make build
./bin/m-mail
```

`make build` はフロントエンドを `static/dist` にビルドし、その成果物を埋め込んだGo APIバイナリを生成します。

現状のViteビルドでは、main JavaScriptチャンクが500kBを超える警告が出る場合があります。MVPでは、セルフホスト前提の認証付きツールであり、コード分割は完了ブロッカーではないためこの警告を許容しています。

### テスト

```sh
make test
cd apps/web && npm run build
```

## 設定

実行時設定は環境変数または `.env` から読み込みます。

| 変数 | 必須 | 説明 |
|------|------|------|
| `APP_SECRET_KEY` | yes | アカウントパスワード暗号化(AES-256-GCM)用32バイトhex鍵。`.env.example` の全ゼロのような、同じバイトの繰り返しだけのプレースホルダ鍵は起動時に拒否 |
| `SESSION_AUTH_KEY` | yes | セッションCookie署名およびCSRF鍵導出用64バイトhex鍵(プレースホルダは同様に拒否) |
| `SESSION_ENC_KEY` | no | セッションCookie暗号化(任意)用32バイトhex鍵 |
| `DB_PATH` | no | SQLite DBパス (デフォルト `./m-mail.db`) |
| `LISTEN_ADDR` | no | HTTP待受アドレス (デフォルト `:8080`) |
| `LOG_LEVEL` | no | `debug`、`info`(デフォルト)、`warn`、`error` |
| `MAX_ACCOUNTS_PER_USER` | no | 1ユーザーが追加できるメールアカウント数(デフォルト `3`、`0` で無制限)。アカウントごとにサーバーでIMAP接続を維持する |
| `MAX_MESSAGE_SIZE_MB` | no | 表示・ダウンロード・添付取得のためにサーバーが読み込むメッセージの最大サイズ(デフォルト `50`)。超えるものは `413` で拒否 |
| `SECURE` | no | HTTPS配下で `true` にするとSecure Cookieを有効化 |
| `APP_NAME` | no | UI表示用アプリ名 (デフォルト `m-mail`) |
| `ACCENT_COLOR` | no | Radix UIアクセント色トークン (デフォルト `blue`) |
| `ALLOW_REGISTRATION` | no | `true`/`false` で2人目以降のセルフ登録を強制的に許可/禁止。設定時はUIの管理者トグルがロックされる。未設定(デフォルト)なら管理者がUIで決定(初期状態は許可) |
| `TRUSTED_PROXIES` | no | `X-Forwarded-For` / `X-Real-IP` を信頼するリバースプロキシのIP/CIDR(カンマ区切り、例 `127.0.0.1,10.0.0.0/8`)。未設定ならこれらのヘッダは無視。プロキシ配下では設定しないと全クライアントがログインレート制限を共有する |
| `ALLOW_PRIVATE_MAIL_HOSTS` | no | デフォルト `false`: ループバック/プライベート/リンクローカルアドレスに解決されるIMAP/SMTPホストを拒否(サーバー経由で内部サービスに到達されるのを防ぐ)。メールサーバーがLAN内やlocalhostにある場合は `true` |

## アーキテクチャ

```text
Browser / React SPA
        |
        v
Go API server (chi)
        |-- gorilla/sessions + gorilla/csrf
        |-- SQLite via modernc.org/sqlite + embedded goose migrations
        |-- IMAP operation connections, notification IDLE loops, and filter polling
        |-- SMTP outbox worker
        |-- SSE broker
        `-- embedded frontend from static/dist
```

MVPではメッセージ本文や添付をDBにキャッシュしません。メッセージ一覧、本文、パート、生 `.eml`、検索結果は必要時にIMAPから取得します。DBにはユーザー、アカウント設定、メールボックスメタデータ、未読数、通知設定、署名、メールフィルタ、SMTP outboxを保存します。

## デプロイメモ

- HTTPSの背後で動かし、`SECURE=true` を設定してセッションCookieにSecureフラグを付与してください。
- `DB_PATH` は永続化してください。Docker構成では `m-mail-data` ボリューム上の `/data/m-mail.db` を使用します。
- SQLiteバックアップはアプリ停止中にDB本体とWALを一緒に取得するか、SQLiteオンラインバックアップ機能を利用してください。
- インターネット公開前にブートストラップ登録を完了してください。
- `APP_SECRET_KEY`、`SESSION_AUTH_KEY`、`SESSION_ENC_KEY` は長期シークレットとして扱ってください。`APP_SECRET_KEY` を変更すると保存済みアカウントパスワードを復号できなくなります。
- `/healthz` はDB可用性を確認し、DB不通時は503を返します。

## ログ運用メモ

ランタイムログには、パスワード、メッセージ本文、MIMEペイロード、宛先一覧の生値を出さないでください。現状の運用ログは内部ID、件数、ホスト名、エラー要約中心です。外部ログ転送時はプロバイダ由来エラーメッセージの内容を確認してください。

## ローカルブラウザ設定

以下は意図的に `localStorage` に保存され、ブラウザごとのローカル設定です。

- レイアウトモード
- テーマモード
- フォルダ折りたたみ状態
- フォルダ並び順
- リモート画像ブロック設定
- メッセージ一覧のソート/表示密度モード

現MVPではサーバー側同期設定ではなくローカル設定のままにしています。クロスブラウザ同期が要件になった時点で見直してください。

## メッセージ削除

- 削除はメッセージをアカウントのゴミ箱(`\Trash` 特殊用途メールボックス、または Trash / Deleted Items などの名前のフォルダ)へ移動します。
- ゴミ箱内のメッセージ、またはゴミ箱のないアカウントでは、確認のうえ完全に削除します。

## Compose挙動

- デフォルト署名は新規メールにのみ自動挿入されます。
- 返信/転送では引用本文を保持し、デフォルト署名は自動挿入しません。必要なら手動で追加できます。

## メールフィルタ

- フィルタはSettingsで設定し、個別に有効/無効を切り替えできます。
- 各フィルタは1つ以上のソースメールボックス条件、1つの移動先メールボックス、最大64条件を持てます。
- 条件は `from`、`to`、`Subject`、任意ヘッダー名/値、ソースメールボックスに対応します。
- フィルタは、メールボックス条件以外を「すべて一致」または「いずれか一致」で評価できます。
- 一致したメールはIMAP移動経路で移動されます。UIは移動元/移動先の両方に対するSSE更新を受け、一覧と未読数が移動後状態へ更新されます。

## 現MVPの非目標

- OAuth2プロバイダログイン
- オフラインメールキャッシュや全文索引
- 共有メールボックス、委任、管理コンソール機能
- メッセージ本文や添付のSQLiteキャッシュ

## ドキュメント

- [TODO.md](TODO.md): 完了までの残タスクの正本

過去の計画ファイルは、このREADMEと [TODO.md](TODO.md) に統合されたため削除しています。
# m-mail

Gmail風のUIを備えた、セルフホスト型のWeb IMAP/SMTPメールクライアントです。

英語版: [README.md](README.md)

このリポジトリは、もう単なるスキャフォールドではありません。Go API、SQLiteストレージ、IMAP/SMTP連携、埋め込みReactフロントエンド、Dockerパッケージングが動作します。ただしまだ本番投入前の段階です。完了と呼ぶ前に残っている作業は [TODO.md](TODO.md) を参照してください。

## 現在の状態

2026-06-18時点:

- Goテストは `make test` で通ります。
- フロントエンドの本番ビルドは `cd apps/web && npm run build` で通ります。
- フロントエンドを `static/dist` に埋め込んだ単一バイナリとしてビルドできます。
- コアMVP機能は実装済みですが、実プロバイダでのスモークテストと本番向けの堅牢化は残っています。

## 実装済み機能

- CSRF保護とログインレート制限つきのCookieセッション認証
- ログインユーザー作成用の登録エンドポイント
- 複数アカウントのIMAP/SMTP CRUDと、IMAP/SMTP接続テスト
- gooseマイグレーションを埋め込んだSQLiteデータベース
- AES-256-GCMによるIMAP/SMTPシークレットの暗号化
- IMAPメールボックス検出と未読数キャッシュ
- メッセージ一覧、メッセージ詳細、フラグ更新、全既読化、フォルダ同期
- 日付/from/subjectによるサーバー側メッセージソート
- 1つのメールボックスまたはアカウント内の全メールボックスを対象にしたIMAP検索
- 対象メールボックススコープ、AND/OR条件、IMAP移動アクションを持つ自動メールフィルタ
- bluemondayによるHTMLメールのサニタイズ
- 安全なContent-Typeヘッダーつきの添付ファイルダウンロード
- 生 `.eml` ダウンロードとメッセージソース表示
- リトライとベストエフォートのSentフォルダAPPENDを備えたSMTP outbox worker
- IMAP APPENDによる下書き作成/更新/削除
- 返信、全員に返信、転送、CC/BCC、デフォルト署名
- SSEベースの新着メール、未読数、フラグ、同期ステータス更新
- フォルダ単位の通知設定と任意のデスクトップ通知
- サイドバー、メールボックスツリー、3種類のレイアウト、ダーク/システムテーマ、検索、アカウント設定、署名、フィルタ、コンテキストメニュー、ドラッグ&ドロップ移動、複数選択移動を備えたReact UI
- 永続SQLiteデータつきのDockerイメージと `docker compose` セットアップ

## まだ本番未準備の領域

- `/api/register` はセルフサービスでユーザー登録できます。インターネット公開時は、より厳格な管理者/招待フローへの置き換えを検討してください。
- 外部IMAP/SMTPプロバイダとの互換性は、まだ十分にスモークテストされていません。
- セキュリティと運用面の堅牢化は未完了です。

## クイックスタート

### 1. `.env` を作成する

```sh
cp .env.example .env
```

`.env` を編集し、プレースホルダーのキーを置き換えます。

```sh
openssl rand -hex 32   # APP_SECRET_KEY
openssl rand -hex 64   # SESSION_AUTH_KEY
openssl rand -hex 32   # SESSION_ENC_KEY, 任意
```

### 2. Dockerで起動する

```sh
docker compose up -d
```

`http://localhost:8080` を開きます。

### 3. ユーザーを作成する

登録エンドポイントでログインユーザーを作成できます。同一メールアドレスの重複登録は `409 EMAIL_TAKEN` になります。

```sh
curl -s -X POST http://localhost:8080/api/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"you@example.com","password":"yourpassword"}'
```

最初のユーザーは常に登録でき、**管理者**になります。それ以降のセルフ登録はデフォルトで許可されており、管理者が **Settings → Administration** で停止/再開できます。`ALLOW_REGISTRATION` 環境変数で固定することもできます。

> **注意:** 新しいインスタンスをインターネットに公開する前に、最初の(管理者)ユーザーを登録してください。それまでは到達できる誰でも管理者になれます。

## 開発

### 前提条件

- Go 1.26+
- Node.js 22+

### セットアップ

```sh
cp .env.example .env
cd apps/web && npm install && cd ../..
```

APIサーバーを起動します。

```sh
make dev-api
```

別のターミナルでViteフロントエンドを起動します。

```sh
make dev-web
```

`http://localhost:5173` を開きます。Viteは `/api` を `http://localhost:8080` にプロキシします。

### ビルド

```sh
make build
./bin/m-mail
```

`make build` はフロントエンドを `static/dist` にビルドし、その後フロントエンドを埋め込んだGo APIバイナリをビルドします。

現在のViteビルドでは、メインJavaScriptチャンクが500 kBを超える警告が出ることがあります。MVPではセルフホストの認証付きツールであり、コード分割は現時点の完了ブロッカーではないため、この警告は許容しています。

### テスト

```sh
make test
cd apps/web && npm run build
```

## 設定

実行時設定はすべて環境変数または `.env` から読み込まれます。

| 変数 | 必須 | 説明 |
|------|------|------|
| `APP_SECRET_KEY` | yes | アカウントパスワードをAES-256-GCMで暗号化するための32バイトhexキー |
| `SESSION_AUTH_KEY` | yes | セッションCookie署名とCSRFキー導出に使う64バイトhexキー |
| `SESSION_ENC_KEY` | no | 任意のセッションCookie暗号化用32バイトhexキー |
| `DB_PATH` | no | SQLiteデータベースパス。デフォルトは `./m-mail.db` |
| `LISTEN_ADDR` | no | HTTP listen address。デフォルトは `:8080` |
| `LOG_LEVEL` | no | 実行時設定用に予約されたログレベル値 |
| `SECURE` | no | HTTPS配下では `true` に設定し、Secure Cookieを有効化します |
| `APP_NAME` | no | UIのアプリ名。デフォルトは `m-mail` |
| `ACCENT_COLOR` | no | Radix UIのアクセントカラートークン。デフォルトは `blue` |
| `ALLOW_REGISTRATION` | no | `true`/`false` で2人目以降のセルフ登録を強制的に許可/禁止。設定時はUIの管理者トグルがロックされる。未設定(デフォルト)なら管理者がUIで決定(初期状態は許可) |
| `TRUSTED_PROXIES` | no | `X-Forwarded-For` / `X-Real-IP` を信頼するリバースプロキシのIP/CIDR(カンマ区切り、例 `127.0.0.1,10.0.0.0/8`)。未設定ならこれらのヘッダは無視。プロキシ配下では設定しないと全クライアントがログインレート制限を共有する |
| `ALLOW_PRIVATE_MAIL_HOSTS` | no | デフォルト `false`: ループバック/プライベート/リンクローカルアドレスに解決されるIMAP/SMTPホストを拒否(サーバー経由で内部サービスに到達されるのを防ぐ)。メールサーバーがLAN内やlocalhostにある場合は `true` |

## アーキテクチャ

```text
Browser / React SPA
        |
        v
Go API server (chi)
        |-- gorilla/sessions + gorilla/csrf
        |-- SQLite via modernc.org/sqlite + embedded goose migrations
        |-- IMAP operation connections, notification IDLE loops, and filter polling
        |-- SMTP outbox worker
        |-- SSE broker
        `-- embedded frontend from static/dist
```

MVPでは、メッセージ本文や添付ファイルを意図的にデータベースへキャッシュしていません。メッセージ一覧、本文、パート、生 `.eml`、検索結果はIMAPからオンデマンドで取得します。データベースにはユーザー、アカウント設定、メールボックスメタデータ、未読数、通知設定、署名、メールフィルタ、SMTP outboxを保存します。

## デプロイメモ

- アプリをHTTPSの背後に置き、`SECURE=true` を設定してセッションCookieにSecureフラグを付けてください。
- `DB_PATH` を永続化してください。DockerセットアップではSQLiteデータを `m-mail-data` ボリュームの `/data/m-mail.db` に保存します。
- SQLiteデータベースとWALファイルは、アプリ停止中にまとめてバックアップするか、SQLiteのオンラインバックアップ機能を使ってください。
- インスタンスをインターネットへ公開する前に、ブートストラップ登録を済ませてください。
- `APP_SECRET_KEY`、`SESSION_AUTH_KEY`、`SESSION_ENC_KEY` は長期運用するシークレットとして扱ってください。`APP_SECRET_KEY` を変更すると、保存済みアカウントパスワードを復号できなくなります。
- `/healthz` はデータベースの可用性を確認し、DBが利用できない場合は503を返します。

## ログに関するメモ

実行時ログには、パスワード、メッセージ本文、MIMEペイロード、完全な宛先リストを含めないでください。現在の運用ログは内部ID、件数、ホスト名、エラー概要を使っています。ログを外部サービスへ転送する前に、プロバイダ由来のエラーメッセージを確認してください。

## ローカルブラウザ設定

以下の設定は意図的に `localStorage` に保存され、ブラウザごとのローカル設定になります。

- レイアウトモード
- テーマモード
- フォルダの折りたたみ状態
- フォルダの並び順
- リモート画像ブロック設定
- メッセージ一覧のソートと密度モード

現在のMVPでは、これらはサーバー側設定ではなくローカル設定のままです。ブラウザ間同期がプロダクト要件になった場合のみ再検討してください。

## 作成画面の挙動

- デフォルト署名は新規メッセージにのみ自動挿入されます。
- 返信と転送では引用内容を保持し、デフォルト署名は自動挿入しません。必要な場合はユーザーが手動で署名を追加できます。

## メールフィルタ

- フィルタはSettingsで設定し、個別に有効化/無効化できます。
- 各フィルタには1つ以上の対象メールボックス条件、1つの移動先メールボックス、最大64個の総条件を指定できます。
- 条件は `from`、`to`、`Subject`、任意のヘッダー名/値ペア、対象メールボックスにマッチできます。
- フィルタは、メールボックス以外の全条件一致、またはいずれかの条件一致を要求できます。
- マッチしたメッセージはIMAP移動パスで移動されます。UIは移動元と移動先の両方のフォルダについてSSE更新を受け取り、メッセージ一覧と未読数を移動後の状態へ更新します。

## 現在のMVPで対象外のもの

- OAuth2プロバイダログイン
- オフラインメールキャッシュまたは全文インデックス
- 共有メールボックス、代理アクセス、管理者コンソール機能
- SQLiteへのメッセージ本文または添付ファイルのキャッシュ

## ドキュメント

- [TODO.md](TODO.md): 完了までの残作業を管理する正本のタスクリストです。

古い計画ファイルは、このREADMEと [TODO.md](TODO.md) に統合した後で削除しました。