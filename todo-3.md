# m-mail TODO Round 3

## [A-1] 設定ページへのリンク追加
- [ ] `apps/web/src/components/layout/TopBar.tsx`
  - DropdownMenu に `<DropdownMenu.Item onClick={() => navigate('/settings')}>Settings</DropdownMenu.Item>` を追加
  - 「Sign out」の上に配置し Separator で区切る

---

## [A-2] リロードでログアウト問題を修正
- [ ] `apps/web/src/App.tsx`
  - `AuthGate` 内の最初の `useQuery` で `isLoading` → `isPending` に変更
  - `if (isLoading && !user)` → `if (isPending && !user)` に変更
  - `if (!user && !isLoading)` → `if (!user && !isPending)` に変更
  - TanStack Query v5 では `isPending = status === 'pending'`（フェッチ前も含む）のため安全

---

## [A-3] ブラウザバックでメール一覧に戻る
- [ ] `apps/web/src/App.tsx`
  - ルート `mailbox/:accountId/:mailboxId/:uid` を追加（同じ `MailboxPage` コンポーネントを使用）
- [ ] `apps/web/src/pages/MailboxPage.tsx`
  - `useParams` に `uid` を追加
  - `selectedUid` の state を廃止。代わりに `uid` param を数値変換して使用
  - メール選択時: `navigate(\`/mailbox/${accountId}/${mailboxId}/${uid}\`)` で URL 更新
  - UID なし URL（メールボックスのみ）では `selectedUid = null`
  - `two-pane-switch` モード: バックボタンクリックで `navigate(-1)` または uid なし URL に遷移
  - `selectedUids` (Record<mailboxId, uid>) の state を `pages` に合わせて `navigate` 呼び出しに置き換える

---

## [A-4] ペインモードを設定ページに追加
- [ ] `apps/web/src/pages/SettingsPage.tsx`
  - Appearance セクションの Color Scheme の下に Layout Mode を追加
  - `useApp` から `layoutMode`, `setLayoutMode` を取得
  - `LayoutMode` 型を import
  - SegmentedControl で 3-pane / 2-pane switch / 2-pane split を選択

---

## [B-1] アカウント名と送信者名の分離

### DB マイグレーション
- [ ] `db/migrations/00003_improvements.sql` を新規作成
  ```sql
  -- +goose Up
  ALTER TABLE accounts ADD COLUMN sender_name TEXT NOT NULL DEFAULT '';
  ALTER TABLE mailboxes ADD COLUMN unread_count INTEGER NOT NULL DEFAULT 0;
  -- +goose Down
  -- (SQLite doesn't support DROP COLUMN easily, migration is one-way)
  ```

### Go バックエンド
- [ ] `internal/storage/db/accounts.go`
  - `Account` struct に `SenderName string \`json:"sender_name"\`` を追加
  - `CreateAccountParams` に `SenderName string \`json:"sender_name"\`` を追加
  - `UpdateAccountParams` に `SenderName string \`json:"sender_name"\`` を追加
  - `CreateAccount` の INSERT に `sender_name` を追加
  - `UpdateAccount` の UPDATE に `sender_name` を追加
  - `scanMailbox`/各 SELECT に `sender_name` を追加
- [ ] `internal/api/handler/send.go`
  - `composeMIME` の From 名を `account.SenderName` に変更（空なら `account.Username`）
  - `account.DisplayName` → `senderName := account.SenderName; if senderName == "" { senderName = account.Username }`

### フロントエンド
- [ ] `apps/web/src/api/types.ts`
  - `Account` 型に `sender_name: string` を追加
- [ ] `apps/web/src/pages/AccountsPage.tsx`
  - `defaultForm` に `sender_name: ''` を追加
  - `FormData` 型（= `CreateAccountRequest & {id?}`）に対応
  - `AccountForm` コンポーネントに `sender_name` の入力フィールドを追加
    - ラベル: 「Sender Name」, placeholder: 「John Doe（相手に表示される名前）」
    - 「display_name」ラベルを「Account Label」などに変更してわかりやすくする
- [ ] `apps/web/src/api/accounts.ts`
  - `CreateAccountRequest`, `UpdateAccountRequest` に `sender_name?: string` を追加

---

## [C-1] 件名・送信者名のエンコーディング修正
- [ ] `internal/imap/fetch.go`
  - `decodeHeader` ヘルパー関数を追加:
    ```go
    func decodeHeader(s string) string {
        dec := mime.WordDecoder{}
        decoded, err := dec.DecodeHeader(s)
        if err != nil { return s }
        return decoded
    }
    ```
  - `"mime"` を import に追加
  - `h.Subject = m.Envelope.Subject` → `h.Subject = decodeHeader(m.Envelope.Subject)`
  - `convertIMAPAddresses` 内の `Name: a.Name` → `Name: decodeHeader(a.Name)`

---

## [C-2] 添付ファイル名のエンコーディング修正
- [ ] `internal/mime/parse.go`
  - `Content-Disposition` の `filename` パラメータと `Content-Type` の `name` パラメータ両方を `decodeRFC2047` でデコードしていることを確認
  - `go-message` ライブラリが params を返す前にデコードしているか動作確認（テストメールで検証）
  - 必要な場合: `filename = decodeRFC2047(filename)` が既に呼ばれているか確認し、呼ばれていない分岐があれば追加

---

## [D-1] 転送ボタン追加
- [ ] `apps/web/src/components/message/MessageView.tsx`
  - `normalizeForwardSubject` 関数を追加:
    ```ts
    function normalizeForwardSubject(subject: string): string {
      const stripped = subject.replace(/^(Fwd?:\s*)+/i, '').trim()
      return `Fwd: ${stripped}`
    }
    ```
  - `buildForwardQuote` 関数を追加:
    ```ts
    function buildForwardQuote(dateStr: string, from: EmailAddress[], text: string): string {
      const dateLabel = new Date(dateStr).toLocaleString()
      const fromLabel = formatAddresses(from)
      return `\n\n---------- Forwarded message ----------\nFrom: ${fromLabel}\nDate: ${dateLabel}\n\n${text}`
    }
    ```
  - `handleForward` 関数を追加（`to` は空、quoteText に転送引用を設定）
  - Header の Flex に「Forward」ボタンを追加（Reply All の隣）

---

## [D-2] 自動メール取得（ポーリング）追加
- [ ] `apps/web/src/components/mailbox/MessageList.tsx`
  - `listMessages` クエリに `refetchInterval: 5 * 60 * 1000` を追加
  - `refetchIntervalInBackground: false` を追加（バックグラウンドタブでは停止）

---

## [E-1] ソート機能追加
- [ ] `apps/web/src/components/mailbox/MessageList.tsx`
  - `sortField: 'date' | 'subject' | 'from'` state を追加（初期値: `'date'`、localStorage 保存）
  - `sortDir: 'asc' | 'desc'` state を追加（初期値: `'desc'`、localStorage 保存）
  - メッセージリストをソートする `sortMessages(msgs, field, dir)` 関数を追加
  - 一覧上部にソートバーを追加（各フィールド名をクリックでソート。現在のソートフィールドには ↑↓ インジケーター）
  - `Date` はデフォルトで `desc`（新しい順）、別フィールド選択時は `asc`

---

## [E-2] 一覧の2表示モード追加
- [ ] `apps/web/src/components/mailbox/MessageList.tsx`
  - `listViewMode: 'card' | 'compact'` state を追加（localStorage に保存）
  - 一覧上部（ソートバーと同行）にモード切り替えボタンを追加（📋 / ☰）
  - `DraggableMessageRow` を card/compact で異なるレイアウトで描画:
    - **card**: 現在の2行レイアウト
    - **compact**: 1行レイアウト（チェック枠 | ★フラグ | 送信者名（幅固定） | 件名（flex） | 日付（右寄せ））

---

## [F-1] 未読件数表示

### DB マイグレーション
- [ ] [B-1] の `00003_improvements.sql` に `mailboxes.unread_count` を含める（上記参照）

### Go バックエンド
- [ ] `internal/storage/db/mailboxes.go`
  - `Mailbox` struct に `UnreadCount int \`json:"unread_count"\`` を追加
  - 全 `scanMailbox*` 関数で `unread_count` を scan するよう更新
  - `UpdateUnreadCount(ctx context.Context, mailboxID string, count int) error` 関数を追加
- [ ] `internal/imap/idle.go`
  - `fetchAndPublishUnread` 関数内で STATUS 結果を DB に保存:
    ```go
    if statusData.NumUnseen != nil {
        _ = cfg.Database.UpdateUnreadCount(ctx, cfg.Mailbox.ID, int(*statusData.NumUnseen))
        // 既存の broker.Publish も維持
    }
    ```

### フロントエンド
- [ ] `apps/web/src/api/types.ts`
  - `Mailbox.unread_count` は既に定義済み → 変更不要
- [ ] API レスポンスに `unread_count` が含まれれば Sidebar は既に正しく表示する → 変更不要

---

## [G-1] 複数メール選択

- [ ] `apps/web/src/store/AppContext.tsx`
  - `checkedUids: Map<string, Set<number>>` （mailboxId → uid の Set）を追加
  - `toggleCheck(mailboxId, uid)` : 単一トグル
  - `rangeCheck(mailboxId, uids)` : 範囲選択（shift+click 用）
  - `clearChecked(mailboxId)` : フォルダ切り替え時にクリア
  - AppContextValue に上記を追加

- [ ] `apps/web/src/components/mailbox/MessageList.tsx`
  - `useApp` から `checkedUids`, `toggleCheck`, `rangeCheck` を取得
  - `DraggableMessageRow` にチェックボックスを追加
    - `<input type="checkbox">` を行左端に配置
    - hover またはチェック済みのとき表示（CSS で制御）
    - `onChange` で `toggleCheck(mailboxId, msg.uid)` を呼ぶ
  - Shift+クリック対応: `lastClickedIdx` を useRef で保持し、shift 時は範囲内の uid を `rangeCheck` に渡す
  - フォルダ切り替え時（mailboxId 変更）に `clearChecked(mailboxId)` を呼ぶ

---

## [G-2] 複数メールの D&D 移動

- [ ] `apps/web/src/components/layout/AppShell.tsx`
  - `useApp` から `checkedUids` を取得
  - `handleDragEnd` の message 処理で:
    - ドラッグされた UID が `checkedUids.get(sourceMailboxId)` に含まれる場合:
      - Set 内の全 UID を `Promise.all` で並列移動
    - 含まれない場合（チェックなし単独 D&D）: 従来通り単一 UID を移動

---

## [H-1] 通知機能の改善（既存実装の確認）

- [ ] 既存実装確認:
  - `useSSE.ts`: `mail.new` → toast + desktop notification ✓
  - `SettingsPage.tsx`: フォルダ別 notify/desktop スイッチ ✓
  - `internal/imap/idle.go`: notify_enabled フォルダへの IDLE 接続 ✓
- [ ] `apps/web/src/pages/SettingsPage.tsx`
  - 通知セクションの上部に説明文を追加:
    「新着メール通知を受け取るには、フォルダごとに通知を有効にしてください。通知が有効なフォルダはリアルタイムで新着を検出します。」
  - デスクトップ通知の権限が denied の場合は警告テキストを表示

---

## コミット分割案

1. `A-1` 設定リンク追加
2. `A-2` リロードログアウト修正
3. `C-1 + C-2` エンコーディング修正
4. `D-1` 転送ボタン
5. `F-1` 未読件数 + `B-1` 送信者名分離 (DBマイグレーション: 00003)
6. `A-3` ブラウザバック対応
7. `A-4 + D-2 + H-1` 設定ページ追加 + 自動取得 + 通知説明文
8. `E-1 + E-2` ソート + 2モード一覧
9. `G-1 + G-2` 複数選択 + D&D移動
