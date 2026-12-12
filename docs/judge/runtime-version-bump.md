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

## Kizu の新規提出を 0.35.0 に切り替える

2026年12月12日に公開 API で公開問題184問と終了済みコンテスト7件を調べたところ、
`kizu025` の公開提出は0件だった。非公開の提出や作問用コードの有無は、この検索では判断できない。
旧版の標準入力や配列のコードには新版でコンパイルできないものがあるため、既存のコードは元の版で実行する。

1. API と Web を先に配布する。`kizu025` だけが有効な間は、提出先も 0.25.0 のままである。
2. [新版を追加する手順](runtime-additions.md#kizu-0350-を追加する)で両方の版を同梱する。
   [rolling](deployment-checks.md) の `publish_runtimes` に `kizu025` を残して `kizu035` を加える。
3. 全台の検証後に両方の版を有効にする。API は新規提出、サンプル検証、コードテストの `kizu025` を `kizu035` に読み替える。
   配布時の API 検証では、`/runtimes` の `items` に新版、`compatibility` に旧版があり、`replacements` が旧版から新版を指すことを確かめる。
   以後の配布でも `runtimes` には両方の ID を含める。

過去の提出とその再ジャッジ、保存済みの判定・生成コードは元の版を使う。
旧版の実体を外す前には、上の手順で作問用コードを再集計し、`--map kizu025=kizu035` でコンパイルを確認する。
公開中の判定コードを非公開で比較する仕組みと、旧版の実行を終了する手順が整うまで旧版は残す。
CPython 3.15 を追加するときは新旧を併用し、Kizu の読み替えは適用しない。
