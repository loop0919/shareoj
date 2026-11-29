# アカウントの停止と公開の急増の通知

運営者が、荒らしのアカウントを停止し、取り消すための手順。
決定の理由は[ADR 0049](adr/0049-suspend-accounts-from-discord.md)にある。

## 使い方

Discordのサーバーで打つ。

| コマンド | 動き |
| --- | --- |
| `/ban target:<ユーザーIDか公開物のURL>` | 確認を出す。「停止する」を押すと停止し、通し番号を返す。「やめる」で何もしない |
| `/unban number:<番号>` | 確認なしで取り消す |

- `target`には、ユーザーIDか、その人の問題・記事・コンテストのURLを入れる。退会済みのアカウントはURLで指定する。
- 通知に載った`/ban target:…`の行は、そのまま打てる。
- 運営者は停止できない。
- すでに停止しているときは、番号を返して何もしない。
- Discordは3秒以内の応答を求める。「応答しませんでした」と出ても処理は進んでいることがある。もう一度打つと、いまの状態が返る。

Discordが使えないとき、またはAIに頼むときは、ターミナルから同じ操作ができる。

```sh
bun scripts/moderation.mjs show <対象>
bun scripts/moderation.mjs ban <対象> [--yes]
bun scripts/moderation.mjs unban <番号>
bun scripts/moderation.mjs list
```

- `SHAREOJ_API_URL`（既定は`https://api.share-oj.net`）と、`SHAREOJ_ACCESS_TOKEN`を読む。トークンを置かないときは、`shareoj login`で保存したものを使う。
- 呼べるのは`OPERATOR_SUBJECTS`に入っているアカウントだけ。
- `ban`は確認を出す。`--yes`で省く。

## 停止で起きること

| もの | 停止したとき |
| --- | --- |
| 本人 | 認証付きのAPIがすべて`401 account_suspended`になる。Webはログアウトして停止の案内を出す。作問CLIも同じ |
| ユーザーID | `deleted_`で始まる値に置き換わり、「退会したユーザー」と表示される。元のユーザーIDはほかの人が取れない |
| 公開中の問題と記事 | 非公開になる |
| 公開予約、定期便への応募 | 取り消す、取り下げる |
| 自分がオーナーのコンテスト | 隠す。一覧にも、ページ、問題、順位表、提出一覧、質問のAPIにも出ない |
| 提出 | 公開の提出一覧と提出の詳細から外れる。集計は変わらない |
| 順位表の行 | 残る。名前だけ置き換わり、提出へのリンクは外れる |
| ほかの人がオーナーのコンテストに入っている問題 | 触らない |
| 下書き、未公開の編集内容 | 残る |

- Cognitoのユーザーは変えない。ログインはできるが、最初のAPIの呼び出しで拒否される。
- 共同作成者がいるコンテストを隠すと、終了前なら共同作成者の問題は公開も削除もできないままになる。終了済みのコンテストから公開された問題は残る。
- 停止した人が別のアカウントを作ることは防がない。

## 取り消しで戻るもの

| 戻る | 戻らない |
| --- | --- |
| ユーザーID、アイコン、外部サービスのアカウント | 非公開にした問題と記事 |
| 隠したコンテスト | 公開予約、定期便への応募 |
| 提出の表示、順位表のリンク | |

- 本人はログインし直せば使える。問題と記事は、本人が見直して公開し直す。
- 元のユーザーIDをほかの人が使っていると、取り消せず、何も変わらない。
- 停止中に終了時刻を過ぎたコンテストは、取り消したあとの次の定期処理で問題が公開される。
- 退会済みのアカウントの停止を取り消すと、隠したコンテストと提出だけが戻る。
- 停止も取り消しも、途中で失敗したら何も変わらない。もう一度実行する。

## 初回設定

1. マイグレーション`053_account_suspensions.sql`を、コードより先に単独で配布する。新しいAPIは認証のたびに停止の記録を読むので、表が先に要る。
2. [Discord Developer Portal](https://discord.com/developers/applications)でアプリを作る。「General Information」の公開鍵（Public Key）と、アプリケーションIDを控える。
3. 自分のDiscordサーバーのID、自分のDiscordユーザーIDを控える（Discordの開発者モードでIDをコピーできる）。
4. GitHubのリポジトリ変数に次の3つを入れる。値はリポジトリに書かない。

   | 変数 | 値 |
   | --- | --- |
   | `DISCORD_PUBLIC_KEY` | アプリの公開鍵 |
   | `DISCORD_GUILD_ID` | サーバーのID |
   | `DISCORD_USER_ID` | 運営者のDiscordユーザーID |

5. mainへ配布する。`infra/api`（変数は`discord_public_key`、`discord_guild_id`、`discord_user_id`）、API、Webの順に配布される。3つがそろわないと`POST /discord/interactions`は置かれない。
6. Developer Portalの「Interactions Endpoint URL」に`https://api.share-oj.net/discord/interactions`を入れて保存する。DiscordがPINGを送るので、配布済みで署名の鍵が合っていないと保存できない。
7. OAuth2のURL generatorで`applications.commands`を選び、できたURLでアプリをサーバーに入れる。
8. コマンドを登録する。ボットのトークンは実行時に渡し、どこにも保存しない。

   ```sh
   DISCORD_APPLICATION_ID=… DISCORD_GUILD_ID=… DISCORD_BOT_TOKEN=… bun scripts/discord-commands.mjs
   ```

9. 試験用のアカウントで`/ban`と`/unban`を試す。

手順5までで、Discordのコマンドが使えない間も、ターミナルから停止できる。

## 公開の急増の通知

短い時間に問題・記事・コンテストが続けて公開されたら、ジャッジの警報と同じチャンネルに知らせる。
条件は、1つのアカウントについてと、サイト全体についての2つ。
数えるのは、問題の公開（予約による公開を含む）、記事の公開、コンテストの公開。コンテストの終了で公開される問題は数えない。
自動では止めない。通知の`/ban target:…`の行で、運営者が止める。

- 設定は`infra/judge`のtfvarsに置く。値は運営者が決め、リポジトリには書かない。0にするとその検出が止まる。

  | 変数 | 意味 |
  | --- | --- |
  | `publication_alert_account_count` | アカウントごとの件数 |
  | `publication_alert_account_minutes` | アカウントごとの時間（分） |
  | `publication_alert_site_count` | サイト全体の件数 |
  | `publication_alert_site_minutes` | サイト全体の時間（分） |
  | `public_site_url` | 通知のリンクに使うサイトのURL |

- 同じアカウントの通知も、サイト全体の通知も、1時間に1回まで。
- bridgeの1分ごとの定期処理が数える。ジャッジの配布で定期処理を止めている間は、検出も止まる。
- 届かないときは、[ジャッジの監視とDiscord通知](judge/observability.md#公開の急増の通知)の確認先を見る。

## ユーザーIDの変更回数

- 24時間に3回まで。8時間に1回ぶん戻る。
- 上限では`429 handle_change_limit`を返し、`Retry-After`に待つ秒数を入れる。
- 停止と取り消しでの置き換えは数えない。
