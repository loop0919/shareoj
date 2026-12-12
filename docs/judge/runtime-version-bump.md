# 問題のコードを新しい言語の版へ移す

[ADR 0055](../adr/0055-move-judge-code-to-new-runtime-versions.md) に従う。
ここでは既に公開を終えた `cpp17` を `cpp23-gcc` に移す例を示す。
マイグレーション056は関数と通知の種類を追加する。既存の問題は関数を呼ぶまで変わらない。

## 移行前の確認

[インフラの手順](../../infra/README.md)でマイグレーション用Lambdaを指定する。
ソースとログは非公開のため、アクセスを制限した手元のディレクトリに保存する。各呼び出しで FunctionError がないことを確認する。

```sh
umask 077
work=.local/runtime-bump/cpp17
mkdir -p "$work"
aws lambda invoke --function-name "$JUDGE_MIGRATION_FUNCTION" \
  --cli-read-timeout 150 --cli-binary-format raw-in-base64-out \
  --payload '{"report":"judge-code-runtimes","runtimes":["cpp17"]}' "$work/before.json"
aws lambda invoke --function-name "$JUDGE_MIGRATION_FUNCTION" \
  --cli-read-timeout 150 --cli-binary-format raw-in-base64-out \
  --payload '{"report":"judge-code-sources","runtimes":["cpp17"]}' "$work/sources.json"
python3 judge/compile-check.py --archive "$RUNTIME_ARCHIVE" --sources "$work/sources.json" \
  --map cpp17=cpp23-gcc --out "$work/report.json"
jq '.results[] | select(.compiled == false) | .uses' "$work/report.json"
```

`RUNTIME_ARCHIVE` には対象の配布で検証したランタイムを指定する。採点台では実行しない。
同一言語の同じソースは1回だけ検査する。失敗箇所とコンパイラのログを読み、環境の準備に失敗した場合は検査をやり直す。
公開中の判定コードに影響があれば、結果の非公開比較と必要な修正が済むまで移行を止める。

## 問題を移す

新しいソースが増えていないか再取得して照合する。対応表と移行先の公開を確かめた上で、
次のSQLを新しいマイグレーションに登録し、レビュー後に配布する。

```sql
SELECT replace_judge_code_runtimes('cpp17','cpp23-gcc');
```

最初の集計を `after.json` に再取得して `jq -e '.judgeCodeRuntimes == []'` で残りがないことを確認する。
失敗した問題がある場合だけ、運営者のハンドルを ACTOR に指定し、送信先を確認して一度だけ実行する。

```sh
jq -e --arg actor "$ACTOR" 'select(.failedProblems | length > 0) |
  {operation:"notify-runtime-replacement", actor:$actor, problems:.failedProblems}' \
  "$work/report.json" > "$work/notify.json" &&
aws lambda invoke --function-name "$JUDGE_MIGRATION_FUNCTION" \
  --cli-read-timeout 150 --cli-binary-format raw-in-base64-out \
  --payload "file://$work/notify.json" "$work/notified.json"
```

## 現在公開している版を上げる場合

CPython 3.15 と Kizu 0.35.0 では、先に [rolling](deployment-checks.md) で新版を追加し、新旧を併用する。
Kizu の移行先は `kizu035` である。[新版を追加する手順](runtime-additions.md#kizu-0350-を追加する)で新旧を同梱する。
`kizu025` を使うコードを再集計し、ソースを取得した上で `--map kizu025=kizu035` でコンパイルを確認する。
旧版の標準入力や配列のコードにはそのままでは通らないものがあるため、失敗した箇所を確認する。

公開中の判定コードを非公開で比較する仕組みと、移行後に旧版だけを公開から外す手順は未実装である。
それらが整うまでこの例だけで切り替えない。旧版の実体を外すのは公開終了後の次の配布とする。
