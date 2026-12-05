# TSFixer

[![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen?style=flat-square)](/LICENSE)
[![CI](https://github.com/aethiopicuschan/tsfixer/actions/workflows/ci.yaml/badge.svg)](https://github.com/aethiopicuschan/tsfixer/actions/workflows/ci.yaml)
[![codecov](https://codecov.io/gh/aethiopicuschan/tsfixer/graph/badge.svg?token=rjESEuvMxS)](https://codecov.io/gh/aethiopicuschan/tsfixer)

デジタル放送のTS(Transport Stream)ファイルに対して、ドロップに起因する映像・音声のノイズを補完して目立たなくするためのツールです。あくまでError Concealmentの範囲での補完を行うものであり、欠落したデータを復元するものではありません。

利用例としては、EDCBの「録画後実行bat」機能を経由して、録画ファイルのドロップ補完を行ったりすることを想定しています。

## インストール方法

Golangの環境が存在する場合は、以下のコマンドでインストールできます。基本的にはこちらを推奨します。

```sh
go install github.com/aethiopicuschan/tsfixer@latest
```

そうでない場合は、[Releases](https://github.com/aethiopicuschan/tsfixer/releases)からお使いのOS・アーキテクチャに合ったアーカイブをダウンロードしてください。展開すると実行ファイル(`tsfixer`、Windowsでは`tsfixer.exe`)が入っているので、PATHの通ったディレクトリに配置すれば利用できます。

### macOSでの注意点

配布しているバイナリはApple Developer IDによる署名・公証を行っていません。そのため、ブラウザでダウンロードした場合はGatekeeperによって「開発元を検証できないため開けません」といった警告が表示され、実行がブロックされることがあります。

これを避けるため、macOSでは`curl`を利用してダウンロードすることを推奨します。`curl`でダウンロードした場合は隔離属性(quarantine)が付与されないため、そのまま実行できます。

```sh
# Apple Siliconの場合 (Intel Macの場合はarm64をamd64に読み替えてください)
curl -fsSL https://github.com/aethiopicuschan/tsfixer/releases/latest/download/tsfixer_darwin_arm64.tar.gz | tar -xz
```

ブラウザでダウンロードして実行がブロックされた場合は、以下のコマンドで隔離属性を削除してから実行してください。

```sh
xattr -d com.apple.quarantine ./tsfixer
```

もしくは、一度実行を試みたあとに「システム設定」→「プライバシーとセキュリティ」の「このまま開く」から許可することもできます。

## 補完の手法について

## バグ報告や機能要望について

GitHubの[Issues](https://github.com/aethiopicuschan/tsfixer/issues)にて受け付けています。バグ報告の際は、可能な限り再現手順や環境情報を添えていただけると助かります。また、PRでの修正提案も歓迎しています。
