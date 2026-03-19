# m-mail 改善計画 Round 3

## 要望一覧と現状分析

| # | 要望 | 現状 | 難度 |
|---|------|------|------|
| A-1 | 設定ページへのリンク | `/settings` ルートはあるが DropdownMenu にリンクなし | 低 |
| A-2 | リロードでログアウト | TanStack Query v5 の `isLoading` 挙動による瞬間的 redirect | 低 |
| A-3 | ブラウザバック対応 | UID が URL に含まれず state 管理のため戻れない | 中 |
| A-4 | ペインモードを設定ページに | TopBar にのみあり Settings にない | 低 |
| B-1 | アカウント名と送信者名を分離 | `display_name` を両方に使っている | 中 |
| C-1 | 件名・送信者名の文字化け | IMAP ENVELOPE の RFC 2047 デコードが未適用 | 中 |
| C-2 | 添付ファイル名の文字化け | `decodeRFC2047` は呼ばれているが不完全な可能性 | 中 |
| D-1 | 転送ボタン | 未実装 | 低 |
| D-2 | 自動メール取得 | SSE+IDLE で notify_enabled フォルダのみ自動更新 | 低 |
| E-1 | 一覧ソート | 未実装（現在は日付降順固定） | 低 |
| E-2 | 一覧の2表示モード | card モード（2行）のみ | 中 |
| F-1 | 未読件数・太文字化 | Sidebar の UI はあるが API が `unread_count` を返していない | 中 |
| G-1/G-2 | 複数選択 + D&D移動 | 単一選択のみ、複数 D&D 未実装 | 高 |
| H-1 | 通知機能 | SSE+Desktop通知は実装済み（既存機能の確認・改善） | 低 |

---

## A. UI/UX 改善

### A-1. 設定ページへのリンク
**変更箇所**: `apps/web/src/components/layout/TopBar.tsx`

DropdownMenu の「Sign out」の上に「Settings」項目を追加し、`navigate('/settings')` で遷移。

---

### A-2. リロードでログアウトする問題
**原因**: TanStack Query v5 で `isLoading` は `status === 'pending' && fetchStatus === 'fetching'` のときのみ `true`。React の初回レンダリング時に `fetchStatus === 'idle'` の瞬間があり `isLoading=false, user=null` になると `<Navigate to="/login">` が発火する。

**修正**: `isPending` (`status === 'pending'`) を使うことで、フェッチ完了前は常に Spinner を表示する。

**変更箇所**: `apps/web/src/App.tsx`
- `isLoading` → `isPending` に変更（2箇所）

---

### A-3. ブラウザバックでメール一覧に戻る
**方針**: メール UID を URL に含める。`/mailbox/:accountId/:mailboxId/:uid` ルートを追加。

**詳細**:
- `App.tsx`: 新ルート `mailbox/:accountId/:mailboxId/:uid` を追加
- `MailboxPage.tsx`:
  - `useParams` で `uid` を取得して `selectedUid` として使う（state 不要）
  - メール選択時は `navigate(/mailbox/${accountId}/${mailboxId}/${uid})` で URL 更新
  - ブラウザバック → uid なし URL → MessageList のみ表示（三ペイン・switch モード）
  - three-pane モードはバック時に `selectedUid=null` として「メッセージを選択してください」表示
- `two-pane-switch` モードはバックで list に戻る（URL ベース）

**変更箇所**: `apps/web/src/App.tsx`, `apps/web/src/pages/MailboxPage.tsx`

---

### A-4. ペインモードを設定ページに追加
**変更箇所**: `apps/web/src/pages/SettingsPage.tsx`

Appearance セクションの Color Scheme の下に Layout Mode の SegmentedControl を追加。
TopBar のレイアウト切り替えは残す（利便性のため）。

---

## B. アカウント名と送信者名の分離

### B-1. `display_name`（ラベル）と `sender_name`（送信者名）の分離

**現状の問題**: `display_name` がアカウント一覧の表示名と SMTP From ヘッダーの名前の両方に使われている。

**変更内容**:

1. **DB マイグレーション** `db/migrations/00003_account_sender_name.sql`:
   ```sql
   ALTER TABLE accounts ADD COLUMN sender_name TEXT NOT NULL DEFAULT '';
   ```
   既存アカウントの `sender_name` は `display_name` の値でマイグレーション時にコピーする。

2. **Go バックエンド**:
   - `internal/storage/db/accounts.go`: `Account` struct に `SenderName string` 追加、SELECT/INSERT/UPDATE を更新
   - `internal/api/handler/send.go` の `composeMIME`: From 名に `account.SenderName`（空なら `account.Username`）を使用

3. **フロントエンド**:
   - `apps/web/src/api/types.ts`: `Account` 型に `sender_name: string` 追加
   - `apps/web/src/pages/AccountsPage.tsx`: フォームに「Sender Name（相手に表示される名前）」欄を追加

---

## C. エンコーディング修正

### C-1. 件名・送信者名の文字化け
**原因**: `internal/imap/fetch.go` の `FetchHeaders` で IMAP ENVELOPE から取得した `Subject` と `Address.Name` に RFC 2047 デコードが適用されていない。go-imap/v2 はサーバーによっては raw エンコード文字列（`=?ISO-2022-JP?B?...?=` など）をそのまま返す。

**修正**: `fetch.go` で `mime.WordDecoder{}.DecodeHeader()` を適用。
- `h.Subject = decodeHeader(m.Envelope.Subject)`
- `convertIMAPAddresses` 内の `Name: a.Name` → `Name: decodeHeader(a.Name)`

**変更箇所**: `internal/imap/fetch.go`

### C-2. 添付ファイル名の文字化け
**調査方針**: `internal/mime/parse.go` の `decodeRFC2047` はすでに呼ばれているが、`go-message` が `Content-Disposition` params の `filename` を返す際に:
- RFC 2047 エンコード形式: `=?UTF-8?B?...?=` → `decodeRFC2047` で処理済みのはず
- RFC 5987 形式: `filename*=UTF-8''%E3%83%86%E3%82%B9%E3%83%88.txt` → `mime.ParseMediaType` が処理

`go-message` が Content-Disposition を raw 文字列で返す場合、両形式への対応を確認して必要なら手動デコードを追加。

**変更箇所**: `internal/mime/parse.go`

---

## D. メール操作の追加

### D-1. 転送ボタン
**変更箇所**: `apps/web/src/components/message/MessageView.tsx`

`handleForward` 関数を追加:
```ts
function handleForward() {
  openCompose({
    accountId,
    replyTo: {
      messageId: '', inReplyTo: '', references: '',
      subject: normalizeForwardSubject(msg.subject || ''),
      to: [],
      quoteText: buildForwardQuote(msg.date, msg.from, msg.text_body || ''),
    },
  })
}
```

Subject のプレフィックス: `Fwd:` (`Re:` と同様に重複を除去)。
Forward 引用は以下の形式:
```
---------- Forwarded message ----------
From: xxx
Date: xxx
Subject: xxx

{元本文}
```

### D-2. 自動メール取得（ポーリング）
**現状**: SSE + IDLE で notify_enabled フォルダは自動更新。notify_enabled=false フォルダは手動リロードのみ。

**修正**: MessageList の `listMessages` クエリに `refetchInterval: 5 * 60 * 1000`（5分）を追加。バックグラウンドタブでは `refetchIntervalInBackground: false` とし、アクティブタブのみポーリング。

**変更箇所**: `apps/web/src/components/mailbox/MessageList.tsx`

---

## E. 一覧の機能拡張

### E-1. ソート機能
**変更箇所**: `apps/web/src/components/mailbox/MessageList.tsx`

- ソート状態: `sortField: 'date' | 'subject' | 'from'`, `sortDir: 'asc' | 'desc'`（localStorage に保存）
- デフォルト: `date desc`（現状と同じ動作）
- ヘッダー行（ソートUIバー）を一覧上部に追加。列名クリックでソート切り替え
- クライアント側でメッセージリストをソート（サーバーは変更不要）

### E-2. 一覧の2表示モード
**変更箇所**: `apps/web/src/components/mailbox/MessageList.tsx`

`listViewMode: 'card' | 'compact'` を state として追加（localStorage に保存）。
一覧上部にモード切り替えボタン（📋 Card / ☰ Compact）を配置。

- **card モード（現在）**: 2行表示（送信者名・日付 / 件名）+ フラグアイコン
- **compact モード（新規）**: 1行表示（チェックボックス | ★ | 送信者名（固定幅） | 件名（flex） | 日付）

---

## F. 未読件数表示

### F-1. サイドバーの未読件数と太文字化

**問題**: `Sidebar.tsx` は `node.mailbox.unread_count` を参照しているが、Go の `ListMailboxes` API はこのフィールドを返していない。

**修正方針**: `mailboxes` テーブルに `unread_count` カラムを追加し、IDLE/NOOP ループで STATUS(UNSEEN) を取得するたびに DB を更新。`ListMailboxes` は DB の値を返す。

**変更内容**:
1. **DB**: `mailboxes.unread_count INTEGER NOT NULL DEFAULT 0` (B-1 と同じマイグレーションファイルに含めるか `00004` で追加)
2. **`internal/storage/db/mailboxes.go`**: `Mailbox` struct に `UnreadCount int` 追加、`UpdateUnreadCount(ctx, mailboxID, count)` 関数追加、`ListMailboxes` の SELECT に `unread_count` 追加
3. **`internal/imap/idle.go`**: `fetchAndPublishUnread` で `cfg.Database.UpdateUnreadCount(ctx, cfg.Mailbox.ID, *statusData.NumUnseen)` を呼ぶ
4. **フロントエンド**: API レスポンスに `unread_count` が含まれれば Sidebar は自動的に表示（既に UI あり）

---

## G. D&D でのメール移動と複数選択

### G-1. 複数メール選択

**変更箇所**: `apps/web/src/store/AppContext.tsx`, `apps/web/src/components/mailbox/MessageList.tsx`

AppContext に `checkedUids: Map<mailboxId, Set<number>>` を追加してグローバルで管理（AppShell の D&D ハンドラーから参照するため）。

MessageList での操作:
- 各行の左端にチェックボックスを表示（hover で表示、チェック済みは常時表示）
- チェックボックスクリック: 単一トグル
- Shift+クリック: 表示順での範囲選択
- Ctrl/Cmd+クリック（または行クリック自体）: 現状のメール開封動作は維持

### G-2. 複数メールの D&D 移動

**変更箇所**: `apps/web/src/components/layout/AppShell.tsx`

`handleDragEnd` でドラッグされたメッセージ UID が `checkedUids` に含まれていれば、選択済み全 UID を対象に `moveMessage` を並列実行（`Promise.all`）。

含まれていなければ現状通り単一 UID を移動。

---

## H. 通知機能の確認と改善

### H-1. 既存実装の確認と改善

**実装済み**:
- `useSSE.ts`: SSE の `mail.new` イベントで toast + Desktop Notification
- `SettingsPage.tsx`: フォルダ別の通知 ON/OFF 設定
- `internal/imap/idle.go`: notify_enabled フォルダへの IDLE 接続

**改善点**:
- `SettingsPage.tsx` の通知セクションに説明文を追加（「通知を受け取るには設定が必要」等）
- A-1 で設定ページへのアクセスが改善されれば通知設定も発見しやすくなる

---

## 実装優先順位

| 優先度 | アイテム | 理由 |
|--------|----------|------|
| 1 | A-1 設定リンク | 1ファイル・即効性高い |
| 2 | A-2 リロード問題 | 基本的なバグ |
| 3 | C-1 件名エンコーディング | ユーザー体験への直接影響 |
| 4 | C-2 添付ファイル名 | 同上 |
| 5 | D-1 転送ボタン | 基本機能の欠如 |
| 6 | F-1 未読件数 | UIはあるが機能しておらず、DBマイグレーション必要 |
| 7 | A-3 ブラウザバック | URL 設計変更を伴う |
| 8 | B-1 送信者名分離 | DBマイグレーション必要 |
| 9 | A-4 ペインモード設定 | 既存機能の追加 |
| 10 | D-2 自動取得 | 小変更 |
| 11 | E-1 ソート | フロントエンドのみ |
| 12 | E-2 2モード一覧 | フロントエンドのみ |
| 13 | G-1/G-2 複数選択+D&D | 最も複雑 |
| 14 | H-1 通知改善 | 既存実装確認 |

---

## DB マイグレーション計画

**00003_improvements.sql** (1ファイルにまとめる):
- `accounts.sender_name TEXT NOT NULL DEFAULT ''` 追加
- `mailboxes.unread_count INTEGER NOT NULL DEFAULT 0` 追加

**注意**: SQLite は `ALTER TABLE ADD COLUMN` のみサポート。既存データへの影響なし（DEFAULT 値で補完）。
