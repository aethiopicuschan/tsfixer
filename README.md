# TSFixer

[![License: MIT](https://img.shields.io/badge/License-MIT-brightgreen?style=flat-square)](/LICENSE)
[![Release](https://img.shields.io/github/v/release/aethiopicuschan/tsfixer?style=flat-square)](https://github.com/aethiopicuschan/tsfixer/releases/latest)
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

### チェックサムの確認

Releasesには、各アーカイブのSHA-256をまとめた`checksums.txt`も含まれています(v0.0.2以前を除く)。ダウンロードしたファイルが破損していないかを確認する場合は、アーカイブと同じディレクトリに`checksums.txt`を置いて、以下のコマンドを実行してください。`OK`と表示されれば問題ありません。

```sh
# Linux
sha256sum --ignore-missing -c checksums.txt
# macOS
shasum -a 256 --ignore-missing -c checksums.txt
```

Windowsの場合は、PowerShellで以下のコマンドを実行し、表示された値が`checksums.txt`に記載されている値と一致することを確認してください(大文字と小文字の違いは無視して構いません)。

```powershell
Get-FileHash tsfixer_windows_amd64.zip -Algorithm SHA256
```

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

### バージョンアップについて

新しいバージョンの `tsfixer` がリリースされた場合、起動時にその旨が表示されます。ただし、自動アップデート機能はありませんので、手動でアップデートしてください。

## 補完の手法について

ドロップの目立ち方は映像や音声の内容によって変わるため、補完の手法はコマンドラインオプションで指定できます。映像と音声でそれぞれ独立に選択可能です。いずれの手法も再エンコードは行わず、損傷した箇所のデータのみを差し替えます。

```sh
# 損傷の内容に応じて、手法を自動で選ぶ場合
tsfixer --input input.ts --output output.ts

# 手法を指定する場合
tsfixer --input input.ts --output output.ts --video freeze --audio silence
```

`video`と`audio`のオプションは省略可能で、既定ではどちらも、損傷の内容に応じて手法を自動で選ぶ `auto` となっています。片方だけを指定した場合、もう片方には `auto` が使われます。補完を行わない場合は `none` を指定してください。利用できる手法は以下のコマンドで確認できます。

```sh
tsfixer --list
```

なお、出力先に既にファイルが存在する場合は、上書きせずにエラーとなります。上書きを許可する場合は `--overwrite` オプションを指定してください。

### 映像 (`--video`)

<!-- prettier-ignore -->
| 値 | 内容 | 見え方 |
| --- | --- | --- |
| `auto` (既定) | 損傷したピクチャごとに、失われた行の割合と画面の動きの大きさから、`freeze`・`slice`・`mv`のうち適した方法を選びます。 | 動きの小さい場面では映像が止まらずに続き、動きの大きい場面で広い範囲が失われた場合は、崩れた絵の代わりに最大0.5秒程度の静止になります。 |
| `freeze` | 損傷したピクチャと、それを参照するピクチャを、直前の正常な絵のコピーに置き換えます。 | ブロックノイズの代わりに、1箇所の損傷につき最大0.5秒程度の静止になります。 |
| `slice` | PピクチャとBピクチャについて、損傷した行(スライス)のみを、参照先の正常な絵の同じ位置のコピーに置き換えます。この方法で補えない損傷は、`freeze`と同じ方法で補完します。 | 静止が画面の一部の帯に限定されます。帯は次のIピクチャまで(最大0.5秒程度)残ることがあり、動きの大きい場面ではずれて見えます。 |
| `mv` | `slice`と同じく損傷した行のみを置き換えますが、同じ位置のコピーではなく、上下の正常な行の動きベクトルに合わせてずらした位置の絵を使います。 | 静止した場面では`slice`とほぼ同じです。パンやスクロールなど動きのある場面では、帯のずれが目立ちにくくなります。場所ごとに動きが異なる場面や、広い範囲が失われた箇所では、効果が小さくなります。 |
| `trim` | 損傷したデータを取り除くだけに留め、補完は再生側のデコーダに任せます。 | 再生ソフトやエンコーダの実装に依存します。 |
| `none` | 映像の補完を行いません。 | - |

`slice`と`mv`が`freeze`と同じ方法に切り替わるのは、以下の場合です。切り替わった箇所では、次の正常なIピクチャまで画面全体が静止します。

- Iピクチャが損傷している場合
- ピクチャのヘッダが失われている場合
- Pピクチャの行が半分を超えて失われている場合
- ピクチャが丸ごと失われている場合

`auto`は、以下の基準で方法を選びます。画面の動きは、損傷したピクチャの正常な行に含まれる動きベクトルから判断します。

| 損傷の内容                                                     | 方法     |
| -------------------------------------------------------------- | -------- |
| Pピクチャの行の損傷で、失われた行が少ないか、動きが小さい      | `mv`     |
| Pピクチャの行の損傷で、失われた行の割合に対して動きが大きい    | `freeze` |
| Bピクチャの行の損傷で、行の1/4以上が失われていて、動きが小さい | `slice`  |
| Bピクチャの行の損傷で、上記以外                                | `mv`     |
| Iピクチャの損傷、ヘッダやすべての行の損失、ピクチャ全体の損失  | `freeze` |

`slice`や`mv`とは異なり、Pピクチャの行が半分を超えて失われていても、動きが小さければ静止させずに補完します。逆に、失われた行が半分以下でも、動きが大きければ静止させます。なお、場面の切り替わりと損傷が重なった場合などには、適切な方法を選べないことがあります。

### 音声 (`--audio`)

<!-- prettier-ignore -->
| 値 | 内容 | 聞こえ方 |
| --- | --- | --- |
| `auto` (既定) | 欠損ごとに、その長さと前後のフレームの内容から、`fade`・`repeat`・`silence`のうち適した方法を選びます。 | 多くの箇所では`fade`と同じです。`fade`を利用できない1フレームのみの欠損が、無音ではなく直前の音で埋まります。 |
| `silence` | 損傷したフレームを、同じチャンネル構成の無音フレームに置き換えます。 | ノイズの代わりに、ごく短い無音になります。 |
| `repeat` | 1フレームのみの欠損に限り、直前の正常なフレームを複製します。それ以上の欠損は`silence`と同じ扱いになります。 | 持続音では無音より目立ちにくくなります。 |
| `fade` | 損傷したフレームを、直前と直後の正常なフレームのコピーで埋めます。元のフレームから離れるほどコピーの音量を下げ、片側6フレーム(約0.13秒)より離れた部分は無音にします。 | 短い欠損では音がほぼ途切れずにつながります。同じ音の繰り返しになるため、音が大きく変化する箇所では、わずかに濁って聞こえることがあります。 |
| `none` | 音声の補完を行いません。 | - |

`fade`は、AAC-LCのうちコピーしても自然につながるフレームのみを利用します。急激に変化する音のフレームや、SBRを使うHE-AACなどのフレームはコピーせず、前後のどちらも利用できない場合は`silence`と同じ結果になります。

`auto`は、前後のフレームのどちらかを`fade`に利用できれば`fade`、どちらも利用できない1フレームのみの欠損であれば`repeat`、それ以外は`silence`と同じ方法で補完します。

### 将来的に実装を予定している手法

以下のような手法にも対応したいと考えています。いずれもGitHubの[Issues](https://github.com/aethiopicuschan/tsfixer/issues)にタスクとして定義しています。その他にも機能追加を予定している場合は、同じくIssueを予め作成してから作業を行います。

- [損傷GOPのみを再エンコードする映像の補完 (外部ffmpegの利用)](https://github.com/aethiopicuschan/tsfixer/issues/3)

また、バグ報告や機能要望も[Issues](https://github.com/aethiopicuschan/tsfixer/issues)にて受け付けています。PRでの修正提案も歓迎しています。

## 関連パッケージ

以下のパッケージを作成して利用しています。いずれも `tsfixer` のために作ったものですが、単体でも利用可能です。

- [github.com/aethiopicuschan/aacsyntax](https://github.com/aethiopicuschan/aacsyntax)
- [github.com/aethiopicuschan/m2vsyntax](https://github.com/aethiopicuschan/m2vsyntax)
