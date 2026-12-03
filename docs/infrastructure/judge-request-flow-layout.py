#!/usr/bin/env python3
"""judge-request-flow.drawio（API から採点台までの流れ、発表のスライド用）の座標と線を書く作業用スクリプト。

依頼の範囲が API からなので、利用者は描かない。
組み立ては drawio_layout.py が行う。スライドに縮めて貼っても読めるよう、文字は 16px にする。
"""
from pathlib import Path

from drawio_layout import (BOTH, CENTER, COMPUTE, DATABASE, EAST, INTEGRATION, MAIN, NETWORK, RES, RIGHT, SHAPE,
                           STORAGE, TOP, WEST, build)
import drawio_layout

OUT = Path(__file__).with_name('judge-request-flow.drawio')
FONT = 'fontSize=16'

# 文字を大きくした分、下の辺から出入りする線のずらし量も広げる（1行 30、2行 50）。
BOTTOM1, BOTTOM2 = (0.5, 1, 30), (0.5, 1, 50)
for kind, style in drawio_layout.FRAME.items():
    drawio_layout.FRAME[kind] = style.replace('fontSize=12', FONT)
RES16 = RES.replace('fontSize=12', FONT)
SHAPE16 = SHAPE.replace('fontSize=12', FONT)
LINE = MAIN + FONT + ';'

# 列の中心 x と行の中心 y。アイコンは 60x60。
RDS_X, API_X, MID_X, EC2_X = 220, 440, 830, 1160
GATEWAY_Y, API_Y, BRIDGE_Y, RESULT_Y = 110, 300, 450, 600
JOB_LINE_X, RESULT_LINE_X = 650, 690  # bridge から S3 へ上る線と、結果キューから bridge へ上る線

# (id, parent, 名前, スタイル, x, y, 幅, 高さ)。座標は絶対座標。
frames = [
    ('cloud', '1', 'AWS Cloud', 'cloud', 120, 0, 1260, 720),
    ('region', 'cloud', '東京リージョン（ap-northeast-1）', 'region', 140, 40, 1220, 660),
    ('vpc-app', 'region', 'VPC（アプリ）', 'vpc', 160, 200, 450, 350),
    ('vpc-pool', 'region', 'VPC（採点台）', 'vpc', 980, 360, 360, 190),
]

# (id, parent, ラベル, スタイル, 中心 x, 中心 y)
icons = [
    ('apigw', 'region', 'Amazon API Gateway', RES16.format(c=NETWORK, s='api_gateway'), API_X, GATEWAY_Y),
    ('s3', 'region', 'Amazon S3', RES16.format(c=STORAGE, s='s3'), MID_X, API_Y),
    ('sqs-requests', 'region', 'Amazon SQS\n要求キュー', RES16.format(c=INTEGRATION, s='sqs'), MID_X, BRIDGE_Y),
    ('sqs-results', 'region', 'Amazon SQS\n結果キュー', RES16.format(c=INTEGRATION, s='sqs'), MID_X, RESULT_Y),
    ('lambda-api', 'vpc-app', 'AWS Lambda\nAPI', RES16.format(c=COMPUTE, s='lambda'), API_X, API_Y),
    ('rds', 'vpc-app', 'Amazon RDS\nPostgreSQL', RES16.format(c=DATABASE, s='rds'), RDS_X, BRIDGE_Y),
    ('lambda-bridge', 'vpc-app', 'AWS Lambda\nbridge', RES16.format(c=COMPUTE, s='lambda'), API_X, BRIDGE_Y),
    ('ec2', 'vpc-pool', 'Amazon EC2\n採点台（1〜5台）', RES16.format(c=COMPUTE, s='ec2'), EC2_X, BRIDGE_Y),
    # VPC の上の辺に載せるゲートウェイは、枠より後に書いて前面に出す。
    # アプリ側は API の列の線ラベルと縦に並ばないよう、上の辺の左寄りに置く。
    ('eigw-app', 'vpc-app', 'Egress-only\nInternet Gateway', SHAPE16.format(c=NETWORK, s='internet_gateway'), 350, 200),
    ('eigw-pool', 'vpc-pool', 'Egress-only\nInternet Gateway', SHAPE16.format(c=NETWORK, s='internet_gateway'), 1260, 360),
]

# (id, 始点, 終点, ラベル, スタイル, 出口, 入口, 折れ点, ラベルを置く点)
edges = [
    ('edge-apigw-to-api', 'apigw', 'lambda-api', 'Lambda 統合', LINE + RIGHT, BOTTOM1, TOP, [], (API_X, 262)),
    ('edge-api-to-rds', 'lambda-api', 'rds', '提出を保存', LINE + RIGHT, WEST, TOP, [(RDS_X, API_Y)], (RDS_X, 380)),
    ('edge-api-to-bridge', 'lambda-api', 'lambda-bridge', '即時起動', LINE + RIGHT, BOTTOM2, TOP, [], None),
    ('edge-bridge-to-rds', 'lambda-bridge', 'rds', '待ちを読む\n結果を保存', LINE + BOTH + CENTER, WEST, EAST, [], None),
    ('edge-bridge-to-s3', 'lambda-bridge', 's3', 'ジョブを置く', LINE + CENTER, (1, 0.25, 0), WEST,
     [(JOB_LINE_X, BRIDGE_Y - 15), (JOB_LINE_X, API_Y)], (725, API_Y)),
    ('edge-bridge-to-requests', 'lambda-bridge', 'sqs-requests', '要求を送る', LINE + CENTER, EAST, WEST, [], (755, BRIDGE_Y)),
    ('edge-requests-to-ec2', 'sqs-requests', 'ec2', '取り出す', LINE + CENTER, EAST, WEST, [], (920, BRIDGE_Y)),
    ('edge-s3-to-ec2', 's3', 'ec2', 'ジョブ・テストデータ', LINE + CENTER, EAST, TOP, [(EC2_X, API_Y)], (990, API_Y)),
    ('edge-ec2-to-results', 'ec2', 'sqs-results', '結果を返す', LINE + CENTER, BOTTOM2, EAST, [(EC2_X, RESULT_Y)], (940, RESULT_Y)),
    ('edge-results-to-bridge', 'sqs-results', 'lambda-bridge', '結果を受け取る', LINE + RIGHT, WEST, (1, 0.75, 0),
     [(RESULT_LINE_X, RESULT_Y), (RESULT_LINE_X, BRIDGE_Y + 15)], (RESULT_LINE_X, 555)),
]


if __name__ == '__main__':
    build(frames, icons, edges, OUT)
