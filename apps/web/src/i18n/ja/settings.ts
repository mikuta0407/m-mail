// Japanese texts of the settings area (see ./index.ts).
export const settings: Record<string, string> = {
  // Signature dialog
  'Edit Signature': '署名の編集',
  'New Signature': '新しい署名',
  'Name': '名前',
  'My signature': '自分の署名',
  'Body': '本文',
  'Your name\nCompany': '氏名\n会社名',
  'The "-- " separator line is added automatically.': '区切り線「-- 」は自動で追加されます。',
  'Set as default': '既定にする',

  // Filter dialog
  'Mailbox': 'フォルダ',
  'From': '差出人',
  'To header': '宛先 (To ヘッダー)',
  'Subject': '件名',
  'Header': 'ヘッダー',
  '(missing folder)': '(存在しないフォルダ)',
  'Mailbox is {name}': 'フォルダが {name}',
  '{field} contains {value}': '{field} に「{value}」を含む',
  'every message': 'すべてのメール',
  'In {folders}: {conditions}': '{folders} 内: {conditions}',
  'Edit Filter': 'フィルタの編集',
  'New Filter': '新しいフィルタ',
  'Move invoices': '請求書を移動',
  'Account': 'アカウント',
  'Enabled': '有効',
  'Disabled': '無効',
  'Match': '一致条件',
  'All conditions': 'すべての条件に一致',
  'Any condition': 'いずれかの条件に一致',
  'Move to': '移動先フォルダ',
  'Choose a folder': 'フォルダを選択',
  'This folder no longer exists. Choose another target.': 'このフォルダはもう存在しません。別の移動先を選んでください。',
  'Conditions': '条件',
  'Add Condition': '条件を追加',
  'Header name': 'ヘッダー名',
  'Contains': '含む文字列',
  '{n}/{max} conditions': '条件 {n}/{max}',
  'A Mailbox condition refers to a folder that no longer exists.': 'フォルダ条件に、存在しないフォルダが指定されています。',
  'Loading folders…': 'フォルダを読み込み中…',
  'No mailboxes are available for this account.': 'このアカウントには利用できるフォルダがありません。',

  // Sortable filter row
  'Drag to reorder': 'ドラッグで並べ替え',

  // Filter import dialog
  'This is not an m-mail filter export.': 'm-mail のフィルタのエクスポートファイルではありません。',
  'The file is not valid JSON.': 'ファイルが正しい JSON ではありません。',
  'Import Filters': 'フィルタのインポート',
  'Adds the filters of an exported JSON file after the existing ones. Folders are matched by name.':
    'エクスポートした JSON ファイルのフィルタを、既存のフィルタの後に追加します。フォルダは名前で照合します。',
  '1 filter in the file.': 'ファイルには 1 件のフィルタがあります。',
  '{n} filters in the file.': 'ファイルには {n} 件のフィルタがあります。',
  'Same account as exported (matched by address)': 'エクスポート元と同じアカウント (アドレスで照合)',
  'All into {account}': 'すべて {account} へ',
  'Import as disabled': '無効としてインポート',
  'Imported 1 filter': '1 件のフィルタをインポートしました',
  'Imported {n} filters': '{n} 件のフィルタをインポートしました',
  'Imported 1 filter, skipped {skipped}:': '1 件のフィルタをインポートし、{skipped} 件をスキップしました:',
  'Imported {n} filters, skipped {skipped}:': '{n} 件のフィルタをインポートし、{skipped} 件をスキップしました:',
  'Import': 'インポート',

  // Admin section
  'Administration': '管理',
  'App name': 'アプリ名',
  'Shown at the top left, on the sign-in page and as the page title.': '画面左上、ログインページ、ページタイトルに表示されます。',
  'Reset to "{name}"': '「{name}」に戻す',
  'Allow new user registration': '新規ユーザーのアカウント作成を許可',
  'Lets anyone who can reach this server create an account.': 'このサーバーにアクセスできる人なら誰でもアカウントを作成できます。',
  'Fixed by the ALLOW_REGISTRATION environment variable. Unset it to control this here.':
    '環境変数 ALLOW_REGISTRATION で固定されています。ここで切り替えるには、この環境変数を削除してください。',

  // Toasts and confirmations
  'At most {max} folders per account can have notifications. Turn one off first.':
    '通知を有効にできるフォルダは 1 アカウントあたり {max} 個までです。先にどれかをオフにしてください。',
  'This folder cannot hold messages, so it cannot be watched.': 'このフォルダはメールを保持できないため、監視できません。',
  'Failed to update notifications': '通知の更新に失敗しました',
  'Failed to reorder filters': 'フィルタの並べ替えに失敗しました',
  'The filters changed meanwhile; the list was reloaded. Try again.':
    'その間にフィルタが変更されたため、一覧を再読み込みしました。もう一度お試しください。',
  'Failed to export filters': 'フィルタのエクスポートに失敗しました',
  'Delete the filter "{name}"?': 'フィルタ「{name}」を削除しますか？',
  'Filter "{name}"': 'フィルタ「{name}」',
  'No result was received for this run; check its target folder.': 'この実行の結果を受信できませんでした。移動先フォルダを確認してください。',
  'This filter is already running.': 'このフィルタはすでに実行中です。',
  'Filter "{name}" failed': 'フィルタ「{name}」の実行に失敗しました',
  'Run all failed': 'すべて実行に失敗しました',
  'Delete the signature "{name}"?': '署名「{name}」を削除しますか？',

  // Appearance
  'Appearance': '表示',
  'Language': '言語',
  'Auto follows the browser language': '「自動」はブラウザの言語に従います',
  'Auto': '自動',
  'Color scheme': 'カラーモード',
  'Choose light, dark, or follow system setting': 'ライト、ダーク、またはシステム設定に従うかを選択します',
  'Light': 'ライト',
  'Dark': 'ダーク',
  'Layout mode': 'レイアウト',
  '3-pane': '3ペイン',
  '2-pane switch': '2ペイン (切替)',
  '2-pane split': '2ペイン (上下分割)',
  'Folder / List / Message side by side': 'フォルダ / 一覧 / メールを横に並べて表示',
  'List and message switch views': '一覧とメールを切り替えて表示',
  'List on top, message below': '上に一覧、下にメールを表示',
  'Block remote images': '外部画像をブロック',
  'Do not load external images in HTML emails until allowed': '許可するまで HTML メールの外部画像を読み込みません',

  // Signatures
  'Signatures': '署名',
  '+ New Signature': '+ 新しい署名',
  'No signatures yet.': 'まだ署名はありません。',
  'Default': '既定',

  // Filters
  'Filters': 'フィルタ',
  'Apply all enabled filters to the existing messages, from the top': '有効なすべてのフィルタを、上から順に既存のメールに適用します',
  'Run all': 'すべて実行',
  'Export': 'エクスポート',
  'Import…': 'インポート…',
  '+ New Filter': '+ 新しいフィルタ',
  'No filters yet.': 'まだフィルタはありません。',
  'Filters are tried from top to bottom; the first one that matches moves the message. Drag ⠿ or use ↑ ↓ to reorder.':
    'フィルタは上から順に試され、最初に一致したフィルタがメールを移動します。⠿ をドラッグするか ↑ ↓ で並べ替えられます。',
  '{account} to {target}': '{account}: {target} へ移動',
  '{account} to (target folder removed — edit to choose one)': '{account}: 移動先フォルダが削除されました (編集して選び直してください)',
  'Move up': '上へ移動',
  'Move down': '下へ移動',
  'Apply this filter to the existing messages': 'このフィルタを既存のメールに適用します',
  'Run now': '今すぐ実行',
  'Failed to delete: {error}': '削除に失敗しました: {error}',

  // Notifications
  'Notifications': '通知',
  'Enable notifications per folder to receive alerts when new mail arrives. Folders with notifications enabled are monitored in real-time via IMAP IDLE.':
    'フォルダごとに通知を有効にすると、新着メールが届いたときに通知されます。通知が有効なフォルダは IMAP IDLE でリアルタイムに監視されます。',
  'Desktop notification permission was denied. Please allow notifications for this site in your browser settings.':
    'デスクトップ通知の許可が拒否されています。ブラウザの設定でこのサイトの通知を許可してください。',
  'Notifications on for {n} of at most {max} folders.': '通知が有効なフォルダ: {n} / 最大 {max}',
  'New mail notifications': '新着メール通知',
  'Get notified when new mail arrives': '新着メールが届いたときに通知します',
  'At most {max} folders per account': '1 アカウントあたり最大 {max} フォルダまでです',
  'Desktop notifications': 'デスクトップ通知',
  'Browser desktop notifications (requires permission)': 'ブラウザのデスクトップ通知 (許可が必要です)',
  'No mailboxes configured. Add a mail account first.': 'フォルダがありません。先にメールアカウントを追加してください。',

  // Run now / Run all dialogs
  'Run filter "{name}"?': 'フィルタ「{name}」を実行しますか？',
  'Apply this filter to all existing messages in {folders}? Matching messages will be moved to {target}.':
    '{folders} 内の既存のメールすべてにこのフィルタを適用しますか？ 一致したメールは {target} に移動されます。',
  'The filter is disabled, but it will still be applied once.': 'このフィルタは無効ですが、今回は 1 回だけ適用されます。',
  'This filter has no Mailbox condition, so there are no folders to apply it to.': 'このフィルタにはフォルダ条件がないため、適用するフォルダがありません。',
  'Run all enabled filters?': '有効なフィルタをすべて実行しますか？',
  'The {n} enabled filters are applied to all existing messages in their source folders, one after another from the top of the list. This may take a while; the result is shown when all are done.':
    '有効な {n} 件のフィルタを、一覧の上から順に、それぞれの移動元フォルダ内の既存のメールすべてに適用します。時間がかかることがあります。すべて完了すると結果が表示されます。',
  'Has header {name}': 'ヘッダー {name} がある',
  'Has no header {name}': 'ヘッダー {name} がない',
  'How the header is tested': 'ヘッダーの判定方法',
  'contains': 'を含む',
  'exists': 'がある',
  'does not exist': 'がない',
  'Add at least one Mailbox condition: the filter only applies to mail in the folders chosen there.': '「フォルダ」の条件を1つ以上追加してください。フィルタはそこで選んだフォルダのメールにだけ適用されます。',
}
