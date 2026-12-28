<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo/uzomuzo-logo-white.png">
    <img src="docs/assets/logo/uzomuzo-logo.png" alt="uzomuzo" width="600">
  </picture>
</h1>

<p align="center"><a href="README.md">English</a> | <strong>日本語</strong></p>

[![CI](https://github.com/future-architect/uzomuzo-oss/actions/workflows/ci.yml/badge.svg)](https://github.com/future-architect/uzomuzo-oss/actions/workflows/ci.yml) [![Dependency Scan](https://github.com/future-architect/uzomuzo-oss/actions/workflows/dependency-scan.yml/badge.svg)](https://github.com/future-architect/uzomuzo-oss/actions/workflows/dependency-scan.yml) [![Go Report Card](https://goreportcard.com/badge/github.com/future-architect/uzomuzo-oss)](https://goreportcard.com/report/github.com/future-architect/uzomuzo-oss) [![Go Reference](https://pkg.go.dev/badge/github.com/future-architect/uzomuzo-oss.svg)](https://pkg.go.dev/github.com/future-architect/uzomuzo-oss) [![Release](https://img.shields.io/github/v/release/future-architect/uzomuzo-oss)](https://github.com/future-architect/uzomuzo-oss/releases/latest) [![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

> この文書は [README.md](README.md) (英語) の翻訳です。内容が食い違うときは英語版が正しいものとします。

**uzomuzo は、依存している OSS のパッケージがまだ保守されているかを調べるコマンドラインツールです。**

調べたいものは次の 4 つの形で渡せます。
- [Package URL](https://github.com/package-url/purl-spec) (PURL。例: `pkg:npm/request@2.88.2`) で書いたパッケージ
- SBOM (プロジェクトの依存パッケージを機械で読める形で並べた一覧。Trivy や Syft で作れます)
- `go.mod`
- npm の `package-lock.json`

結果は依存パッケージ 1 つにつき 1 行で出ます。1 行には、どうすればよいか (`ok`・`caution`・`replace`・`review`) と、その理由 (例: 「レジストリで非推奨になっている」「何年も誰もコミットしていない」) が並びます。対応しているのは npm、PyPI、Maven、Cargo、Go modules、NuGet、RubyGems、Packagist、Hex です。

<!-- demo video: uzomuzo-scan-lifecycle.mp4 (22 s). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

## すぐに試す

**1. インストールする** (Go 1.26 以上が必要です。ビルド済みのバイナリは「[インストール](#インストール)」にあります):

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
```

**2. GitHub のトークンを設定する** (この例では無くても動きますが、あると結果が正確になります):

```bash
export GITHUB_TOKEN=$(gh auth token)   # with the GitHub CLI logged in; for public repositories, a token without scopes also works
```

GitHub CLI でログイン済みなら、この 1 行で設定できます。公開リポジトリだけを調べるなら、権限 (scope) の無いトークンでも足ります。

**3. パッケージを 2 つ調べる:**

```bash
uzomuzo scan -f table pkg:golang/github.com/pkg/errors@v0.9.1 pkg:npm/request@2.88.2
```

このコマンドを実行すると、2 行の表が出ます。実際の出力は英語版の [Quick Start](README.md#quick-start) を見てください。英語版の出力は、実際にコマンドを実行した結果で作り直しているので、日本語版には写していません。

結果は次のとおりです。
- `request` は `replace` (EOL-Confirmed) になります。npm が公式に非推奨にしたからです。
- `pkg/errors` は `caution` (Stalled) にとどまります。2020 年から新しいバージョンが出ておらず、保守の点数も低いものの、終了を宣言した人はいないからです。

引数はどれも PURL で、`pkg:<エコシステム>/<名前>@<バージョン>` の形です。`-f table` を付けずに 3 個以下を調べると、表のあとにパッケージごとの詳しい報告 (判定の根拠、脆弱性情報、リンク) も出ます。4 個以上で詳しい報告が欲しいときは `-f detailed` を付けます。

### 表の読み方

| 列 | この列で分かること | 値 |
| --- | --- | --- |
| **STATUS** | どうすればよいか | `ok` そのまま使ってよい · `caution` 様子を見ながら移行を計画する · `replace` 別のパッケージに置き換える · `review` 人が確かめる |
| **LIFECYCLE** | なぜそう判断したか | 保守の状態。Active、Stalled、EOL-Confirmed など 7 種類あります (全種類は「[判定の一覧](#判定の一覧)」) |
| **BUILD** | ビルドの工程に悪いコードを混ぜ込まれにくいか | OpenSSF Scorecard の 6 項目 (コードレビュー、依存のバージョン固定など) から付けた 0〜10 点の等級 ([詳しく](docs/build-integrity.md))。データが足りないときと、STATUS が既に `replace` のときは `—` |

## なぜ必要か

Trivy、Grype、Snyk のような脆弱性スキャナーが報告するのは、**既に知られている CVE** です。そのパッケージをまだ誰かが保守しているかは教えてくれません。今日 CVE が 0 件のパッケージでも、既に放置されていることがあります。その場合、あとで脆弱性が見つかっても、修正は出ないかもしれません。

たとえば `pkg:npm/dicer@0.3.1` は非推奨になっておらず、リポジトリもアーカイブされていないので、一見問題はありません。ところが、深刻度が HIGH の脆弱性が直されないまま残っていて、人によるコミットも 2 年以上ありません。古いバージョンの `multer` を使う Express のアプリは、`busboy` を通して `dicer` に間接的に依存していることがあります。脆弱性スキャナーは「CVE 1 件」と出すだけですが、uzomuzo はこれを **EOL-Effective** (事実上の保守終了) と判定し、`replace` と出します。

📊 本番のシステムで使われている 16,000 個の OSS パッケージを調べたところ、48.5% が Stalled か保守終了でした。CVE の件数を数えるだけでは、このことは分かりません。([FIRST VulnCon 2026](https://www.first.org/conference/vulncon26/program#pThe-CVE-Blind-Spot-Defeating-Hidden-EOLs-and-Repo-Jacking-with-Engineering-Triage-Code-Diet) での発表 — [スライド](docs/presentations/vulncon2026.pdf))

uzomuzo は脆弱性スキャナーの代わりではありません。`ok` は保守の状態についての判定で、使っているバージョンに脆弱性が無いという意味ではありません。両方を使ってください。脆弱性スキャナーは既知の CVE を見つけ、uzomuzo は誰も保守していない依存パッケージを見つけます。uzomuzo は、Trivy や Syft が作った SBOM をそのまま読めます (下の「よくある使い方」)。

## インストール

| バイナリ | 役割 | ビルド済みバイナリがある環境 |
| --- | --- | --- |
| `uzomuzo` | `scan`: 依存パッケージが保守されているかを調べる | Linux、macOS、Windows (amd64、arm64) |
| `uzomuzo-diet` | `uzomuzo diet` として実行する: 依存パッケージを外しやすい順に並べる (「[Dependency Diet](#dependency-diet)」) | Linux の amd64 だけ |

**ビルド済みのバイナリ:** [GitHub Releases](https://github.com/future-architect/uzomuzo-oss/releases/latest) から入手できます。リリースごとに `checksums.txt` があります。

**Go でインストールする:**

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo-diet@latest   # optional; needs cgo and a C compiler
```

2 行目の `uzomuzo-diet` は任意です。入れるには cgo と C コンパイラが要ります。

**ソースからビルドする:**

```bash
git clone https://github.com/future-architect/uzomuzo-oss.git
cd uzomuzo-oss
go build -o uzomuzo ./cmd/uzomuzo
CGO_ENABLED=1 go build -o uzomuzo-diet ./cmd/uzomuzo-diet  # requires a C compiler
```

`uzomuzo-diet` のビルドには C コンパイラが要ります。

できた 2 つのバイナリは、`PATH` の通ったディレクトリに置いてください (`go install` は `go env GOBIN` に、それが空なら `$(go env GOPATH)/bin` に置きます)。`uzomuzo diet` は `PATH` から `uzomuzo-diet` を探して動かします。

**GitHub のトークン:** `GITHUB_TOKEN` が無くても uzomuzo は動きますが、警告が出ます。パッケージの情報、Scorecard の点数、脆弱性情報は [deps.dev](https://deps.dev) から取るので、トークンは要りません。一方、コミットの履歴は GitHub から取るので、トークンが要ります。トークンが無いと一部の判定が粗くなり、リポジトリがアーカイブされていることも、Scorecard が報告したときにしか分かりません。`--include-actions`、`--fail-on archived`、`--fail-on disabled` は、トークンが無いと実行を断ります。詳しくは [Analysis Precision and `GITHUB_TOKEN`](docs/usage.md#analysis-precision-and-github_token) (英語) を見てください。

## よくある使い方

**自分のプロジェクトの依存パッケージを調べる。** Go モジュールのディレクトリで、引数もパイプの入力も付けずに `uzomuzo scan` を実行すると、そこの `go.mod` を読みます。npm のプロジェクトでは `package-lock.json` (`lockfileVersion` が 2 か 3 のもの) を読みます。両方あるディレクトリでは `go.mod` を読み、そのことを画面に出します。パイプの入力があるとそちらを先に読むので、スクリプトや CI では `uzomuzo scan --file go.mod` や `--file package-lock.json` と書いてください。`package-lock.json` で、開発のためだけにインストールされる依存パッケージと、git や手元のファイルから入れたと記録された依存パッケージは調べません。それしか無いプロジェクトは、`--fail-on` を付けても終了コード 0 で終わり、何も評価しなかったことを画面に出します。ほかの言語やロックファイルでは、Trivy や Syft で CycloneDX 形式 (JSON) の SBOM を作り、パイプで渡します。

```bash
uzomuzo scan                                          # reads go.mod or package-lock.json in the current directory
uzomuzo scan --file package-lock.json                 # names the file, for scripts and CI
trivy fs . --format cyclonedx | uzomuzo scan --sbom -  # reads the SBOM from standard input
```

1 行目は今いるディレクトリの `go.mod` か `package-lock.json` を読み、2 行目は指定したファイルを読みます。3 行目は標準入力から SBOM を読みます。

SBOM、`go.mod`、`package-lock.json` に直接依存かどうかが書かれていれば、既定では直接依存だけを調べます。間接依存の問題は、それを引き込んでいる直接依存を更新して直すからです。間接依存は調べないので、`--fail-on` の判定にも入りません。間接依存も調べるには `--show-transitive` を付けます。

**CI のビルドを止める。** `--fail-on` に判定の名前を書くと、その判定になった依存パッケージが 1 つでもあれば、終了コード 1 で終わります。

```bash
trivy fs . --format cyclonedx | uzomuzo scan --sbom - --fail-on eol-confirmed,eol-effective
```

`eol-confirmed` だけでは EOL-Effective のパッケージで止まらないので、両方を書きます。`--fail-on` に値を 1 つでも書けば、[OSV](https://osv.dev) (OSS の脆弱性データベース) に悪意のあるパッケージとして登録されたバージョンでも止まります。ほかの値やオプション (`archived`、`dormant-release`、`--deny-licenses`) は [CI Gating](docs/usage.md#ci-gating-with---fail-on) (英語) にあります。

<!-- demo video: uzomuzo-node-ipc-fail-on-malicious.mp4 (24 s, `--fail-on malicious` on
     node-ipc 12.0.1 then 14.0.0). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

**ワークフローが使っている GitHub Actions を調べる。** Actions も OSS の依存パッケージです。

```bash
uzomuzo scan --file .github/workflows/ci.yml
```

**リポジトリを 1 つ調べる。** `uzomuzo scan https://github.com/expressjs/express` は、そのリポジトリ自体が保守されているかを調べます。リポジトリの中の依存パッケージを調べるものではありません。`--include-actions` を付けると、そのリポジトリのワークフローが使う Actions も調べます。

**JSON・CSV・SARIF で出力する。** `--format json`、`csv`、`sarif` が使えます。`sarif` は pull request に注釈を付けるときに使います ([ワークフローの例](docs/integration-examples.md#pull-request-annotations-github-code-scanning)、英語)。

すべての入力の形式とオプションは [Usage](docs/usage.md) に、Trivy・Syft・コンテナ・定期実行との組み合わせ方は [Integration Examples](docs/integration-examples.md) にあります (どちらも英語)。

## 判定の一覧

パッケージごとに、次の 7 種類のどれかの判定 (LIFECYCLE) が付きます。表には、判定ごとのよくある根拠と、その判定のときの STATUS を並べました。

| 判定 | よくある根拠 | STATUS |
| --- | --- | --- |
| **Active** | 最近も人がコミットしている、新しいバージョンが出ているなど、保守が続いている | `ok` |
| **Legacy-Safe** | 最近の動きは無いが、脆弱性の危険はほとんど見当たらない。止まったまま安定している | `ok` |
| **Stalled** | 保守の動きが減ってきているが、終了の宣言は無い | `caution` |
| **EOL-Scheduled** | 保守終了の予定日が公表されているが、その日はまだ来ていない | `caution` |
| **EOL-Effective** | 公式には終わっていないが、深刻度が HIGH・CRITICAL か不明の脆弱性が直されず、保守もされていない | `replace` |
| **EOL-Confirmed** | レジストリが、パッケージかそのバージョンの終了をはっきり示している (非推奨、取り下げ、放棄、移転) | `replace` |
| **Review Needed** | 判断に必要なデータが足りない。または、リリースのされ方に人が確かめるべき点がある | `review` |

判定にかかわらず `replace` になる場合が 2 つあります。
- そのバージョンが、OSV に悪意のあるパッケージとして登録されている。表には、その登録の ID が出ます。
- リポジトリがアーカイブされていて、調査そのものは成功した。表の判定の後ろに `· archived` が付きます。

判定ごとの細かい条件と JSON の項目は、[Lifecycle details](docs/usage.md#lifecycle-details) (英語) にあります。判定と一緒に出る注意書きも、同じ場所で説明しています。注意書きが出るのは、公開されたばかりのバージョン、新しいパッケージ、レジストリに無いパッケージ名、npm パッケージのメンテナーのメールアドレスのドメインについてです。主な判定の出力例は [Sample Output](docs/sample-output.md) (英語) にあります。

## Dependency Diet

`uzomuzo diet` は別の問いに答えます。**どの依存パッケージから外すべきか。外すのはどれくらい大変か。** 直接依存 (npm の workspace 内のパッケージを除く) を 1 つずつ見て、次の 3 つをもとに順位を付けます。
- 外したときに一緒に消えるパッケージの数
- 自分のソースコードでそのパッケージを使っている箇所の数
- 判定 (LIFECYCLE) などの健全性の指標

SBOM には依存ツリー (CycloneDX の `dependencies`) が入っている必要があります。言語ごとの準備は [Prerequisites](docs/diet.md#prerequisites) (英語) にあります。

> **試験的な機能です。** diet は報告するだけで、ファイルを書き換えたり依存パッケージを外したりはしません。実際には使っているパッケージを `unused` (使われていない) や `trivial` (外すのが簡単) と出すことがあるので、外す前に確かめてください ([Accuracy](docs/diet.md#accuracy)、英語)。別のバイナリ `uzomuzo-diet` が要ります (「[インストール](#インストール)」)。

```bash
trivy fs . --format cyclonedx | uzomuzo diet --sbom - --source .
```

[fastapi/fastapi](https://github.com/fastapi/fastapi) で実行した出力の例 (直接依存 18 個、間接依存 35 個、Trivy の SBOM) は、英語版の [Dependency Diet](README.md#dependency-diet) にあります。表の列の意味は次のとおりです。

| 列 | 意味 |
| --- | --- |
| SCORE | 外す優先度 (大きいほど先に外す) |
| EFFORT | 外す手間。trivial (使っている箇所がほとんど、または全く見つからない) / easy / moderate / hard |
| REMOVES | このパッケージを外すと一緒に消える間接依存の数 |
| REMAINS | `yes` なら、別のパッケージを通して依存ツリーに残る |
| IMPORTS / CALLS | このパッケージを使っているファイルの数と呼び出しの数。切り離す手間の目安 |
| STATUS | ここでは `scan` の判定 (LIFECYCLE) か `Archived` が入る (`ok` や `replace` ではない)。データが無ければ空 |

英語版に載せた fastapi の出力では、`fastapi-cli` は 18 個中 5 位です。使っている箇所は 1 か所だけで、外すと間接依存も 7 個減らせるので、少ない手間で効果が大きい候補です。一方、233 ファイルで使われている `pydantic` (17 位) は、最初に手を付ける候補ではありません。

diet は [tree-sitter](https://tree-sitter.github.io/) で Go、Python、JavaScript/TypeScript、Java のソースを読みます。点数の付け方、Maven・Gradle での準備、外す作業を計画して進める [Claude Code の skill](claude-skills/) は [Diet Command](docs/diet.md) (英語) にあります。

## ほかのツールとの違い

| できること | Trivy / Grype | OpenSSF Scorecard | endoflife.date | **uzomuzo** |
| --- | --- | --- | --- | --- |
| 既知の脆弱性の検出 | ○ | 一部 | × | 一部 (deps.dev 経由) |
| リポジトリ単体の健全性の点数 | × | ○ (17 項目) | × | ○ (Scorecard 経由) |
| **プロジェクトの全依存パッケージの保守状態** | × | × | × | **○** |
| **知名度や利用者の少ない無数のパッケージの保守終了** | × | × | 約 400 プロジェクト | **複数の手がかりから推定** |
| **人のコミットとボットのコミットの区別** | × | × | 該当なし | **○** |
| **GitHub Actions の健全性** | × | × | × | **○** |
| 保守状態の分け方 | 該当なし | 該当なし | 2 区分 (終了か継続か) | **7 区分。区分ごとに取るべき対応を示す** |
| 一度に調べられる数 | 該当なし | 1 回に 1 リポジトリ | 該当なし | **1 回に 5,000 個以上の PURL** |

これらのツールの役割分担は [Landscape Comparison](docs/landscape.md) (英語) にあります。

### 実際に見つけた例

主な OSS を uzomuzo で調べ、見つけたことを各プロジェクトに報告しました。

| プロジェクト | Issue / PR | 見つけたこと |
| --- | --- | --- |
| Grafana | [grafana/grafana#121911](https://github.com/grafana/grafana/issues/121911) | リリース用のワークフローで、アーカイブされた Action を使っていた。Grafana 側で修正された |
| Vault | [hashicorp/vault#31899](https://github.com/hashicorp/vault/issues/31899) | アクセス制御 (ACL) の層で、アーカイブされた mitchellh のパッケージを 3 つ使っていた |
| Trivy | [aquasecurity/trivy#10484](https://github.com/aquasecurity/trivy/pull/10484) | アーカイブされた go-homedir を使っていた。標準ライブラリに置き換えた |
| Next.js | [vercel/next.js#92479](https://github.com/vercel/next.js/discussions/92479) | 非推奨の @vercel/kv を使っていた。@upstash/redis への移行を Discussion で提案した |

どれも CVE は 0 件で、脆弱性スキャナーは何も報告していませんでした。20 の主なプロジェクトを調べた結果は [full scan results](docs/case-studies/scan-results-oss-2026-04.md) (英語) にあります。

## ドキュメント

ドキュメントは英語だけです。

| 文書 | 内容 |
| --- | --- |
| [Usage](docs/usage.md) | すべての入力の形式とオプション、出力の形式、`--fail-on`、設定、ログ |
| [Sample Output](docs/sample-output.md) | 主な判定ごとの出力例、表の出力、`go.mod` を読んだときの出力 |
| [Diet Command](docs/diet.md) | 外す優先順位の決め方、精度、SBOM を作るツール、Claude Code での進め方 |
| [Integration Examples](docs/integration-examples.md) | Trivy・Syft、コンテナ、pull request の注釈、定期実行 |
| [Build Integrity](docs/build-integrity.md) | BUILD の等級の計算方法 |
| [Landscape Comparison](docs/landscape.md) | 問題の全体像と、ほかのツールとの役割分担 |
| [Library Usage](docs/library-usage.md) | Go のライブラリとしての使い方、保守終了の一覧を自前で用意して組み込む方法 |
| [Data Flow](docs/data-flow.md) | どの API を呼び、どう判定するか |
| [Development Guide](docs/development.md) | ビルド、テスト、プロジェクトの構成、文書中の出力例の再生成 |
| [PURL Identity Model](docs/purl-identity-model.md) | パッケージの識別子の解決と、重複の取り除き方 |
| [License Resolution](docs/license-resolution.md) | ライセンスの解決と正規化 |
| [Claude Code Skills](claude-skills/) | LLM を使って、保守が終わった依存パッケージの影響をたどる作業と、依存パッケージを外す作業 |
| [VulnCon 2026 Slides](docs/presentations/vulncon2026.pdf) | FIRST VulnCon 2026 の発表「The CVE Blind Spot」 |

## 名前の由来

**うぞうむぞう**と読みます。日本語の「有象無象」から取りました。

仏教で「有象」は形のあるもの、「無象」は形の無いものを指します。合わせた「有象無象」は、もともと「目に見えるものも見えないものも含めた、世の中のすべて」を意味していました。

今のソフトウェアのサプライチェーンも同じです。見えている直接依存と、見えていない間接依存が無数に集まっています。**uzomuzo** は、依存ツリーに含まれるパッケージのひとつひとつを照らして、その全体を見通せるようにします。

## 作者

[Vuls](https://github.com/future-architect/vuls) (GitHub のスターが 12,000 を超える、OSS の脆弱性スキャナー) の作者 kotakanbe が開発しています。Vuls が既知の脆弱性を見つけるのに対し、uzomuzo は**ソフトウェアのサプライチェーン全体の保守状態を前もって管理する**ことを目指しています。

## スポンサー

uzomuzo が役に立ったら、[GitHub Sponsors](https://github.com/sponsors/kotakanbe) で開発を支援していただけるとうれしいです。

[![GitHub Sponsors](https://img.shields.io/github/sponsors/kotakanbe?style=for-the-badge&logo=github&label=Sponsor)](https://github.com/sponsors/kotakanbe)

## ライセンス

Apache License 2.0 です。詳しくは [LICENSE](LICENSE) を見てください。
