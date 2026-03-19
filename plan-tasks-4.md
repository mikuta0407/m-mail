# m-mail 改善計画 Round 4

## 問題分析と対応方針

| # | 問題 | 原因 | 難度 |
|---|------|------|------|
| A | ソートが現在ページのみ | `sortMessages()` がクライアント側で `data.messages`（1ページ分）だけをソート | 高 |
| B | 日付に時刻が入らない | `formatDate` が今日以外は `month/day` のみ返す | 低 |
| C | ISO-2022-JP 未デコード | `mime.WordDecoder` はデフォルトで US-ASCII/UTF-8 しか処理しない。`CharsetReader` 未設定 | 低 |
| D | 縦分割ペインの幅調整不可 | three-pane の MessageList 幅が `300px` 固定 | 中 |
| E | アカウント設定の場所不明 | サイドバー最下部の `⚙️ Accounts` は気づきにくい。TopBar DropdownMenu にもリンクなし | 低 |
| F | Notifications セクション折りたたみ | SettingsPage で Notifications が常時展開 | 低 |
| G | 未読件数・太文字化されない | `UpdateUnreadCount` は IMAP IDLE 中のみ呼ばれる。notify_enabled=false フォルダや手動 sync 後は更新されない | 中 |

---

## A. サーバーサイドソート

### 問題
クライアント側の `sortMessages()` は `data.messages`（現在ページの最大 50 件）のみソートする。
全体ソートには全 UID のエンベロープ情報が必要。

### 対応方針
`FetchHeaders` に `sortField`/`sortDir` を追加してサーバーサイドでソートする。

- **date ソート**: UID 降順（現状）/ UID 昇順（date asc）のみで完結。ENVELOPE 不要。
- **from/subject ソート**: 全 UID の ENVELOPE をバッチ取得 → Go でソート → ページ分の UID を決定 → 詳細 FETCH。

### 変更箇所

**バックエンド**
- `internal/imap/fetch.go`: `FetchHeaders(ctx, client, mailboxName, page, pageSize, sortField, sortDir)` に拡張
  - `date asc/desc`: UID スライスを asc/desc に反転してそのままページ取得
  - `from/subject asc/desc`:
    1. 全 UID の ENVELOPE のみ FETCH（`imap.FetchItemEnvelope`）
    2. Go でソート
    3. ページ対象 UID を確定
    4. FLAGS + ENVELOPE + SIZE を FETCH して返す
- `internal/api/handler/messages.go`: `?sort=date&dir=desc` クエリパラメータを受け取り `FetchHeaders` に渡す

**フロントエンド**
- `apps/web/src/api/messages.ts`: `listMessages` の `params` に `sort` / `dir` を追加
- `apps/web/src/components/mailbox/MessageList.tsx`:
  - クエリキーを `['messages', mailboxId, page, sortField, sortDir]` に変更
  - `sortField`/`sortDir` を `listMessages` に渡す
  - クライアント側の `sortMessages()` 呼び出しを削除（サーバーがソート済みを返す）

---

## B. 日付表示に時刻を含める

### 変更箇所
`apps/web/src/components/mailbox/MessageList.tsx` の `formatDate`

```ts
// 修正前
return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
// 修正後
return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
       + ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
```

---

## C. ISO-2022-JP デコード対応

### 問題
Go 標準の `mime.WordDecoder` は `CharsetReader` が nil のとき UTF-8 / US-ASCII のみ対応。
`=?ISO-2022-JP?B?...?=` 形式のエンコードがそのまま返る。

### 対応方針
`golang.org/x/net/html/charset` はすでに間接依存に含まれている (`golang.org/x/net v0.51.0`)。
`charset.NewReaderLabel` を `WordDecoder.CharsetReader` にセットするだけ。

### 変更箇所
`internal/imap/fetch.go` の `decodeHeader`:

```go
import "golang.org/x/net/html/charset"

func decodeHeader(s string) string {
    dec := mime.WordDecoder{CharsetReader: charset.NewReaderLabel}
    decoded, err := dec.DecodeHeader(s)
    if err != nil { return s }
    return decoded
}
```

`internal/mime/parse.go` の `decodeRFC2047` も同様に修正。

---

## D. 三ペインの縦分割線をドラッグで幅調整

### 変更箇所
`apps/web/src/pages/MailboxPage.tsx` の three-pane レイアウト

`two-pane-split` で実装済みの水平ドラッグと同じ方法で垂直方向に実装:
- `listWidthPercent` state（初期値 25%）
- マウスダウンで `isDraggingVert` フラグ
- `mousemove` で `clientX` からパーセント計算（min 15%, max 50%）
- 縦境界線（幅 5px、`col-resize` カーソル）を MessageList と MessageView の間に配置
- localStorage に保存（`threePane.listWidth`）

---

## E. アカウント設定へのアクセス改善

### 問題
サイドバー最下部の `⚙️ Accounts` は視認しにくい。

### 対応
TopBar の DropdownMenu に `Accounts` 項目を追加（Settings の上）。

---

## F. Notifications を折りたたみ

### 変更箇所
`apps/web/src/pages/SettingsPage.tsx`

`notifOpen` state（デフォルト `false`）を追加。
Notifications 見出し行にトグルボタン（▶/▼）を配置し、折りたたみ時はフォルダ一覧を非表示。

---

## G. 未読件数の更新タイミング修正

### 問題
`UpdateUnreadCount` は IDLE ループ内（notify_enabled フォルダのみ）でしか呼ばれない。
- notify_enabled=false フォルダ → 常に 0
- 手動 sync 後 → 更新されない

### 対応方針

**Go バックエンド**:
- `internal/imap/fetch.go`: `FetchHeaders` 内で SELECT 後に `STATUS (UNSEEN)` を発行し、未読数を第4戻り値として返す
- `internal/api/handler/messages.go` の `ListMessages`: `FetchHeaders` から取得した未読数で `db.UpdateUnreadCount` を呼ぶ
- `internal/api/handler/messages.go` の `Sync`: 同様に更新

**注意**: STATUS を毎回発行するとパフォーマンスに影響するため、SELECT 結果の `NumUnseen` が利用可能ならそちらを優先する。

---

## 実装順序

1. C: ISO-2022-JP (1ファイル・最小変更)
2. B: 日付時刻
3. F: Notifications 折りたたみ
4. E: アカウント設定アクセス
5. G: 未読件数更新
6. D: 縦ペイン幅調整
7. A: サーバーサイドソート（最も複雑）
