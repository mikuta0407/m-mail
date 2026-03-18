# m-mail Phase 2 TODO

凡例: [ ] 未着手 / [~] 進行中 / [x] 完了

---

## A. 文字エンコーディング対応

- [ ] A-1: `golang.org/x/text/encoding` を go.mod に追加
- [ ] A-2: `internal/mime/parse.go` にcharset→UTF-8変換を追加 (text/plain, text/html)
- [ ] A-3: `mime.WordDecoder` にカスタムデコーダを登録 (Subject, From, To 等のヘッダ)
- [ ] A-4: Shift_JIS / EUC-JP / ISO-2022-JP で動作確認

---

## B. サイドバー改善

- [ ] B-1: `Mailbox[]` をツリー構造に変換するユーティリティ関数を実装
- [ ] B-2: MailboxItem をネスト対応に書き換え (インデント表示)
- [ ] B-3: 親フォルダに折りたたみ/展開ボタン (▶/▼) を追加
- [ ] B-4: 展開状態を `localStorage` に永続化 (デフォルト全展開)
- [ ] B-5: 未読件数バッジを階層表示対応で維持
- [ ] B-6: `@dnd-kit/sortable` でフォルダ順序のD&Dを実装
- [ ] B-7: フォルダ順序を `localStorage` に保存・読み込み
- [ ] B-8: 行間・フォントサイズ縮小
- [ ] B-9: 特殊フォルダにアイコン付与 + Separator で分離表示

---

## C. レイアウトモード

- [ ] C-1: `AppContext` に `layoutMode` ('three-pane' | 'two-pane-switch' | 'two-pane-split') を追加
- [ ] C-2: `localStorage` でモードを永続化
- [ ] C-3: トップバーにレイアウト切替トグル (アイコンボタン3つ) を追加
- [ ] C-4: `MailboxPage.tsx` を `layoutMode` に応じて描画分岐
- [ ] C-5: `two-pane-switch` モード実装 (uid選択でペイン切替、戻るボタン付き)
- [ ] C-6: `two-pane-split` モード実装 (上下分割、リサイズハンドル)

---

## D. 返信改善

- [ ] D-1: Re: 正規化ロジックを実装 (`/^(Re:\s*)+(.*)/i`)
- [ ] D-2: 返信時に引用テキストを本文末尾に挿入
- [ ] D-3: ComposeModal に `cc: string[]` フィールドとUIを追加
- [ ] D-4: 「全員に返信」ボタンを MessageView に追加
- [ ] D-5: Reply All ロジック実装 (To/Cc のマージと自分のアドレス除外)
- [ ] D-6: バックエンドの送信API が cc を受け付けるか確認・対応

---

## E. 署名機能

- [ ] E-1: `signatures` テーブルの migration ファイルを作成
- [ ] E-2: `internal/storage/db/signatures.go` に CRUD を実装
- [ ] E-3: `GET/POST /api/signatures` エンドポイントを実装
- [ ] E-4: `PUT/DELETE /api/signatures/:id` エンドポイントを実装
- [ ] E-5: `apps/web/src/api/signatures.ts` を作成
- [ ] E-6: Settings ページに署名管理UIを追加 (一覧・作成・編集・削除)
- [ ] E-7: ComposeModal で選択されたアカウントのデフォルト署名を自動挿入

---

## F. メールのフォルダ移動 (D&D)

- [ ] F-1: IMAP MOVE 実装 (`internal/imap/`) - RFC 6851 または COPY+DELETE
- [ ] F-2: `POST /api/.../messages/:uid/move` エンドポイントを実装
- [ ] F-3: `apps/web/src/api/messages.ts` に `moveMessage` を追加
- [ ] F-4: `@dnd-kit/core` でメール行を draggable にする
- [ ] F-5: サイドバーのフォルダを droppable にする
- [ ] F-6: ドロップ時に move API 呼び出し + キャッシュ invalidate

---

## G. eml ファイル保存

- [ ] G-1: `GET /api/.../messages/:uid/raw` エンドポイントを実装
- [ ] G-2: IMAP FETCH BODY[] でraw取得しレスポンス
- [ ] G-3: Content-Disposition に件名ベースのファイル名を設定 (RFC 5987 エンコード)
- [ ] G-4: MessageView に「eml保存」ボタンを追加
- [ ] G-5: フロントエンドで `download` 属性に `<subject>.eml` をセットしてダウンロード

---

## H. アカウント編集

- [ ] H-1: `PUT /api/accounts/:accountID` エンドポイントを実装
- [ ] H-2: `apps/web/src/api/accounts.ts` に `updateAccount` を追加
- [ ] H-3: AccountsPage の各行に「編集」ボタンを追加
- [ ] H-4: 既存の追加ダイアログを編集モードで再利用 (値のプリフィル)

---

## I. アカウント接続テスト

- [ ] I-1: `POST /api/accounts/test-connection` エンドポイントを実装 (IMAP ダイアル)
- [ ] I-2: タイムアウト 10秒、エラーメッセージを返す
- [ ] I-3: フロントエンドに `testConnection` API 関数を追加
- [ ] I-4: アカウント追加/編集ダイアログに「接続テスト」ボタンとフィードバック表示

---

## J. バグ修正: ページ・フォルダ切替

- [ ] J-1: `selectedUid` を `mailboxId` ごとに管理 (Map または URL パラメータ化)
- [ ] J-2: ページ切替時に選択中メールが閉じないよう修正 (同一フォルダ内)
- [ ] J-3: `page` ステートを `mailboxId` 変化時に `1` にリセット

---

## K. 右クリックコンテキストメニュー

- [ ] K-1: Radix UI `ContextMenu` をメール行に適用
- [ ] K-2: 既読/未読・フラグ・削除・eml保存のメニュー項目を実装
- [ ] K-3: 「フォルダに移動」サブメニューを実装
- [ ] K-4: 送信済みフォルダ限定「新規メッセージとして編集」を実装
- [ ] K-5: サイドバーのフォルダに右クリックメニューを追加 (再同期・全既読)
- [ ] K-6: バックエンドに `POST /api/.../mailboxes/:mailboxID/mark-all-read` を実装
- [ ] K-7: IMAP `STORE 1:* +FLAGS (\Seen)` で全既読処理
- [ ] K-8: 完了後メッセージ一覧・未読数キャッシュを invalidate

---

## L. 再読み込みボタン

- [ ] L-1: `POST /api/.../mailboxes/:mailboxID/sync` エンドポイントを実装
- [ ] L-2: `apps/web/src/api/mailboxes.ts` に `syncMailbox` を追加
- [ ] L-3: メール一覧ヘッダーに再読み込みボタン (🔄) を追加
- [ ] L-4: 同期完了後にメッセージ一覧・未読数を invalidate

---

## M. メールソース表示

- [ ] M-1: G-1 の raw エンドポイントを流用 (text/plain レスポンス)
- [ ] M-2: MessageView に「ソース」ボタンを追加
- [ ] M-3: Radix UI Dialog でソーステキストを `<pre>` 表示

---

## N. ダークモード

- [ ] N-1: `AppContext` に `colorScheme` ('light' | 'dark' | 'system') を追加
- [ ] N-2: `localStorage` でスキームを永続化
- [ ] N-3: `main.tsx` の `<Theme>` の `appearance` を動的に設定
- [ ] N-4: `prefers-color-scheme` メディアクエリで system モードに対応
- [ ] N-5: **設定ページ (SettingsPage)** にライト/ダーク/システム切替UIを追加

---

## 依存パッケージ追加

- [ ] `go get golang.org/x/text`
- [ ] `npm install @dnd-kit/core @dnd-kit/sortable @dnd-kit/utilities`
