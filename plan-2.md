# m-mail 改善計画 (Phase 2)

## 概要

Phase 2 では UX・機能面での大幅な改善を行う。
バックエンド拡張・フロントエンド刷新の両面から実施。

---

## 1. 文字エンコーディング対応

### 背景
現在は `go-message` のデフォルト処理のみ。Shift_JIS / EUC-JP / ISO-2022-JP のメールで
文字化けが発生する。

### 方針
- `golang.org/x/text/encoding` パッケージで charset を判定・変換
- `internal/mime/parse.go` の本文デコード処理に charset → UTF-8 変換を追加
- 対象: メール本文 (text/plain, text/html) および件名・差出人名のヘッダデコード
- `mime.WordDecoder` にカスタム charset デコーダを登録することで Subject 等も対処

---

## 2. サイドバー改善

### 2-1. フォルダ階層表示
- `INBOX/子フォルダ` のような `name` を `/` で分割しツリー構造に変換
- フロントエンドで `Mailbox[]` → ツリーノード型に変換するユーティリティを実装
- 子フォルダはインデント (左パディング) で表現
- 折りたたみ/展開ボタン (▶/▼) を親フォルダの左に表示
- 展開状態を `localStorage` に `{ accountId: { mailboxName: expanded } }` 形式で永続化
- デフォルトは全展開

### 2-2. 未読件数・太字
- `unread_count > 0` のフォルダ名を太字表示 (既存の実装を踏襲)
- 件数バッジは既存の Badge コンポーネントを流用

### 2-3. フォルダ順序変更
- `localStorage` に `{ accountId: { mailboxId: sortOrder } }` を保存
- ドラッグ&ドロップ: `@dnd-kit/core` + `@dnd-kit/sortable` を使用
- 特殊フォルダ (Inbox / Sent / Drafts / Trash / Junk) はデフォルト順を維持しつつ上書き可能

### 2-4. 行間縮小
- `MailboxItem` の `py` を `"1"` → `"0"` に変更
- フォントサイズは `size="1"` (現在 `size="2"`) に変更

---

## 3. レイアウトモード

3種類のモードをトップバーのトグルで切り替え。設定は `localStorage` に永続化。

| モード | 構成 |
|--------|------|
| `three-pane` | サイドバー + メール一覧 + メール本文 (現状) |
| `two-pane-switch` | サイドバー + メール一覧 → クリックでペインがメール本文に切替 |
| `two-pane-split` | サイドバー + 右側 (上: メール一覧 / 下: メール本文) |

### 実装
- `MailboxPage.tsx` の内部で `layoutMode` を受け取りレンダリングを分岐
- `AppContext` または `localStorage` で `layoutMode` を管理
- `two-pane-switch` では `selectedUid` が null のとき一覧を、セットされたときメール本文を表示
- `two-pane-split` では CSS flex の `flex-direction: column` + `resizable` (CSS のみ) で上下分割

---

## 4. 返信改善

### 4-1. Re: 自動付与
- `Re:` プレフィックスの正規化: `/^(Re:\s*)+(.*)/i` でまとめて `Re: $2` に変換

### 4-2. Reply All (全員に返信)
- `To` = 元メールの `From` + 元メールの `To` から自分を除いたもの
- `Cc` = 元メールの `Cc` から自分を除いたもの
- ComposeModal に `to: string[]`, `cc: string[]` フィールドを追加
- バックエンドの送信 API も `cc` を受け付けるよう拡張 (既存の実装を確認)

### 4-3. 引用
- 返信時に本文テキストエリアの下に引用ブロックを挿入
  ```
  > 2024-01-01 12:00 Taro Yamamoto <taro@example.com> wrote:
  > 元のメール本文 (text_body を使用)
  ```
- html_body がある場合は text_body にフォールバック

---

## 5. 署名機能

### バックエンド
- `signatures` テーブルを追加 (migration)
  - `id`, `user_id`, `name`, `body`, `is_default`, `created_at`
- CRUD API: `GET/POST /api/signatures`, `PUT/DELETE /api/signatures/:id`
- アカウントに `default_signature_id` を持たせる (オプション)

### フロントエンド
- Settings ページに「署名」セクションを追加
- 新規作成・編集・削除 UI
- ComposeModal: デフォルト署名を本文末尾に自動挿入 (編集可能)
- 返信時は署名を挿入するかどうかをコンポーズ時に切替可能

---

## 6. メールのフォルダ移動 (D&D)

### バックエンド
- `POST /api/accounts/:accountID/mailboxes/:mailboxID/messages/:uid/move`
  - body: `{ "target_mailbox_id": "..." }`
  - IMAP `MOVE` コマンド (RFC 6851) または `COPY` + `STORE \Deleted` + `EXPUNGE`

### フロントエンド
- メール一覧の各行を `@dnd-kit` の draggable にする
- サイドバーのフォルダを droppable にする
- ドロップ時に move API を呼び出し、両メールボックスのキャッシュを invalidate

---

## 7. eml ファイル保存

### バックエンド
- `GET /api/accounts/:accountID/mailboxes/:mailboxID/messages/:uid/raw`
  - IMAP `FETCH uid BODY[]` でraw メッセージを取得
  - `Content-Type: message/rfc822`
  - `Content-Disposition: attachment; filename="<件名>.eml"` (件名は RFC 5987 エンコード)
  - 件名が空の場合は `message-<uid>.eml` にフォールバック

### フロントエンド
- MessageView のツールバーに「保存」ボタン追加
- `<a href={rawURL} download="<subject>.eml">` でブラウザダウンロード
- ファイル名はフロントエンド側でも `msg.subject` から生成し `download` 属性に設定
  (バックエンドの Content-Disposition より優先される)

---

## 8. アカウント編集

### バックエンド
- `PUT /api/accounts/:accountID` エンドポイントを追加
  - 既存の `POST /api/accounts` と同じバリデーション
  - パスワードが空文字の場合は既存パスワードを維持

### フロントエンド
- AccountsPage の各アカウント行に「編集」ボタン
- 追加ダイアログと同じフォームを編集モードで再利用 (既存値をプリフィル)

---

## 9. アカウント追加時の接続テスト

### バックエンド
- `POST /api/accounts/test-connection`
  - body: IMAP/SMTP 接続情報
  - IMAP: ダイアルして `LOGIN` を試み、成功したら切断して 200 を返す
  - タイムアウト: 10秒
  - 失敗時は `{ "error": "IMAP: connection refused" }` を返す

### フロントエンド
- アカウント追加/編集ダイアログに「接続テスト」ボタン
- テスト中はスピナー、結果を inline で表示

---

## 10. バグ修正: ページ・フォルダ切替

### ページ切替時にメールを維持
- `selectedUid` を `mailboxId` ごとに管理 (`Map<mailboxId, uid>`)
- または URL パラメータに uid も含める (`/mailbox/:accountId/:mailboxId/:uid?`)

### フォルダ切替時にページリセット
- `page` ステートを `mailboxId` ごとに管理
- `useEffect` で `mailboxId` 変化を検知して `page = 1` にリセット

---

## 11. 右クリックコンテキストメニュー

### メール一覧の右クリック
- 既読にする / 未読にする
- フラグ付き / 外す
- フォルダに移動 (サブメニュー)
- 削除 (ゴミ箱へ移動)
- eml として保存
- **送信済みフォルダのみ**: 新規メッセージとして編集 (下書きとして ComposeModal に開く)

### フォルダ(サイドバー)の右クリック
- 新着メール確認 (再同期)
- 全て既読にする
  - バックエンド: `POST /api/.../mailboxes/:mailboxID/mark-all-read`
    - IMAP `STORE 1:* +FLAGS (\Seen)` を実行
  - フロントエンド: 完了後メッセージ一覧・未読数キャッシュを invalidate

### 実装
- Radix UI の `ContextMenu` コンポーネントを使用

---

## 12. フォルダ分類 (特殊フォルダの分離表示)

- サイドバーで特殊フォルダ (Inbox / Sent / Drafts / Trash / Junk / Archive) と
  ユーザー作成フォルダを `Separator` で分ける
- 特殊フォルダは上部に固定表示
- アイコンを付与: 📥 受信 / 📤 送信済み / 📝 下書き / 🗑 ゴミ箱 / ⚠️ 迷惑メール

---

## 13. 再読み込みボタン

### バックエンド
- `POST /api/accounts/:accountID/mailboxes/:mailboxID/sync`
  - IMAP の `STATUS` または `SELECT` + `FETCH` で差分取得
  - 既存の sync ロジックを再実行

### フロントエンド
- メール一覧ヘッダーに再読み込みボタン (🔄)
- クリックで sync API を呼び出し、完了後メッセージ一覧を invalidate

---

## 14. メールソース表示

### バックエンド
- `GET /api/.../messages/:uid/raw` (7. eml と同エンドポイント)

### フロントエンド
- MessageView に「ソースを表示」ボタン
- Dialog / Modal でソースを `<pre>` タグに表示
- 横スクロール対応

---

## 15. ダークモード

- Radix UI Themes の `<Theme appearance="dark">` に切り替えるだけで基本対応
- 切替ボタンは**設定ページ (SettingsPage) 内**に配置
- 選択した appearance (`light` / `dark` / `system`) を `localStorage` に保存
- `system` の場合は `prefers-color-scheme` メディアクエリで自動追従
- `AppContext` で `colorScheme` を管理し `main.tsx` の `<Theme>` に反映

---

## 依存パッケージ追加

### Go
- `golang.org/x/text` (既に間接依存の可能性あり、直接使用に追加)

### npm
- `@dnd-kit/core`
- `@dnd-kit/sortable`
- `@dnd-kit/utilities`

---

## 実装優先順位

| 優先度 | 項目 |
|--------|------|
| 高 | 文字エンコーディング対応、バグ修正 (10)、ダークモード |
| 中 | サイドバー改善、レイアウトモード、返信改善、再読み込み |
| 中 | eml保存、メールソース表示、アカウント編集・接続テスト |
| 低 | 署名、D&D移動、右クリックメニュー、フォルダ分類 |
