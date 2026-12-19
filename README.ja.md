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

パッケージ名、SBOM、`go.mod` のどれかを渡すと、依存 1 つにつき 1 行で結果を出します。1 行には「どうすればよいか」(`ok`・`caution`・`replace`・`review`) と、その理由 (例:「登録所が非推奨にした」「何年も誰もコミットしていない」) が並びます。対応しているのは npm、PyPI、Maven、Cargo、Go modules、NuGet、RubyGems、Packagist、Hex です。

<!-- demo video: uzomuzo-scan-lifecycle.mp4 (22 s). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

## すぐに試す

**1. 入れる** (Go 1.25 以上。ほかの入れ方は「[入れ方](#入れ方)」):

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
```

**2. GitHub のトークンを設定する** (無くても動きますが、あると結果が正確になります):

```bash
export GITHUB_TOKEN=$(gh auth token)   # 公開 repo だけなら、権限 (scope) の無いトークンで足ります
```

**3. パッケージを 2 つ調べる:**

```bash
uzomuzo scan -f table pkg:golang/github.com/pkg/errors@v0.9.1 pkg:npm/request@2.88.2
```

上のコマンドで、2 行の表が出ます。実際の出力は、英語版の [Quick Start](README.md#quick-start) に載せています (この出力は CI が実際に実行して定期的に書き換えるので、英語版だけに置いています)。

引数は [Package URL](https://github.com/package-url/purl-spec) (`pkg:<エコシステム>/<名前>@<版>`) です。`-f table` を付けないと、表のあとにパッケージごとの詳しい報告 (判定の根拠、脆弱性の勧告、リンク) も出ます。

### 表の読み方

| 列 | 答えている問い | 値 |
| --- | --- | --- |
| **STATUS** | どうすればよいか | `ok` そのまま使ってよい · `caution` 様子を見ながら移行を計画する · `replace` 置き換える · `review` 人が確かめる |
| **LIFECYCLE** | なぜそう判断したか | 保守の状態。Active、Stalled、EOL-Confirmed など 7 種類 (一覧は「[判定の一覧](#判定の一覧)」) |
| **BUILD** | リリースのビルドが改ざんされにくいか | OpenSSF Scorecard の検査と SLSA の来歴から付けた等級 ([詳しく](docs/build-integrity.md))。データが無ければ `—` |

上の例では、`request` は npm が公式に非推奨にしたので `replace` (EOL-Confirmed) です。`pkg/errors` は 2020 年から新しい版が出ておらず、保守の点数も低い (Stalled) ものの、終了を宣言した人はいないので `caution` にとどまります。

## なぜ必要か

Trivy、Syft、Snyk のような脆弱性スキャナーが報告するのは、**既に知られている CVE** です。そのパッケージをまだ誰かが保守しているかは教えてくれません。今日 CVE が 0 件のパッケージでも、既に放置されていることがあります。その場合、あとで脆弱性が見つかっても修正は出ません。

たとえば `pkg:npm/dicer@0.3.1` は非推奨にもなっておらず、repo もアーカイブされていないので、一見問題はありません。ところが、直されていない重大度 HIGH の脆弱性があり、人によるコミットが 2 年以上ありません。しかも Express のアプリに `busboy → multer` を通って入り込んでいます。スキャナーは「CVE 1 件」と出すだけですが、uzomuzo はこれを **EOL-Effective** (事実上の保守終了) と判定し、`replace` と出します。

📊 本番で使われている 16,000 個のパッケージを調べたところ、48% に保守の面での危険がありました。Trivy、Syft、cdxgen のような SCA ツールは、そのどれも指摘しませんでした。([FIRST VulnCon 2026](https://www.first.org/conference/vulncon26/program#pThe-CVE-Blind-Spot-Defeating-Hidden-EOLs-and-Repo-Jacking-with-Engineering-Triage-Code-Diet) での発表 — [スライド](docs/presentations/vulncon2026.pdf))

uzomuzo は脆弱性スキャナーの代わりではありません。両方を使ってください。スキャナーは既知の CVE を見つけ、uzomuzo は誰も面倒を見ていない依存を見つけます。uzomuzo は、スキャナーが作った SBOM をそのまま読むこともできます (下の「よくある使い方」)。

## 入れ方

| バイナリ | すること | 配布しているもの |
| --- | --- | --- |
| `uzomuzo` | `scan`: 依存が保守されているかを調べる | Linux、macOS、Windows (amd64、arm64) |
| `uzomuzo-diet` | `uzomuzo diet` として動く: 依存を外しやすい順に並べる (「[Dependency Diet](#dependency-diet)」) | Linux amd64 だけ |

**ビルド済みのバイナリ:** [GitHub Releases](https://github.com/future-architect/uzomuzo-oss/releases/latest) から入手できます。リリースごとに `checksums.txt` があります。

**Go で入れる:**

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo-diet@latest   # 任意。cgo と C コンパイラが要ります
```

**ソースからビルドする:**

```bash
git clone https://github.com/future-architect/uzomuzo-oss.git
cd uzomuzo-oss
go build -o uzomuzo ./cmd/uzomuzo
CGO_ENABLED=1 go build -o uzomuzo-diet ./cmd/uzomuzo-diet  # C コンパイラが要ります
```

**GitHub のトークン:** `GITHUB_TOKEN` が無くても uzomuzo は動き、警告を出します。パッケージの情報、Scorecard の点数、脆弱性の勧告は [deps.dev](https://deps.dev) から取るので、トークンは要りません。コミットの履歴と、repo がアーカイブされているかは GitHub から取るので、トークンが要ります。これが無いと、一部の判定が粗くなります。詳しくは [Analysis Precision and `GITHUB_TOKEN`](docs/usage.md#analysis-precision-and-github_token) (英語) を見てください。

## よくある使い方

**自分のプロジェクトの依存を調べる。** Go のモジュールなら、引数なしで `uzomuzo scan` を実行すると `go.mod` を読みます。ほかの言語では、Trivy や Syft で CycloneDX 形式の SBOM を作り、パイプで渡します。

```bash
uzomuzo scan                                          # 今いるディレクトリの go.mod を読む
trivy fs . --format cyclonedx | uzomuzo scan --sbom -  # Trivy が読める言語なら何でも
```

既定では、直接の依存だけを並べます。間接の依存の問題は、それを引き込んでいる直接の依存を更新して直すからです。全部を見たいときは `--show-transitive` を付けます。

**CI のビルドを止める。** `--fail-on` を付けると、指定した判定の依存が 1 つでもあれば、終了コード 1 で終わります。

```bash
trivy fs . --format cyclonedx | uzomuzo scan --sbom - --fail-on eol-confirmed,eol-effective
```

`eol-confirmed` だけでは EOL-Effective のパッケージで止まらないので、両方を書きます。`--fail-on` に何か 1 つでも書けば、OSV の悪性パッケージの勧告に名前が載った版でも止まります。ほかの値やオプション (`archived`、`dormant-release`、`--deny-licenses`) は [CI Gating](docs/usage.md#ci-gating-with---fail-on) (英語) にあります。

<!-- demo video: uzomuzo-node-ipc-fail-on-malicious.mp4 (24 s, `--fail-on malicious` on
     node-ipc 12.0.1 then 14.0.0). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

**ワークフローが使っている GitHub Actions を調べる。** Actions も OSS の依存です。

```bash
uzomuzo scan --file .github/workflows/ci.yml
```

**repo を 1 つ調べる。** `uzomuzo scan https://github.com/expressjs/express` は、その repo 自体が保守されているかを調べます。repo の中の依存を調べるものではありません。`--include-actions` を付けると、その repo のワークフローが使う Actions も調べます。

**機械で読む形で出す。** `--format json`、`csv`、`sarif` が使えます。`sarif` は pull request に注釈を付けるときに使います ([ワークフローの例](docs/integration-examples.md#pull-request-annotations-github-code-scanning)、英語)。

入力の種類とオプションの全部は [Usage](docs/usage.md) に、Trivy・Syft・コンテナ・定期実行との組み合わせ方は [Integration Examples](docs/integration-examples.md) にあります (どちらも英語)。

## 判定の一覧

パッケージごとに、次の 7 種類のどれかの判定 (LIFECYCLE) が付きます。STATUS の列は、この判定で決まります。

| 判定 | 意味 | STATUS |
| --- | --- | --- |
| **Active** | 最近も人がコミットし、新しい版が出ている | `ok` |
| **Legacy-Safe** | 最近の動きは無いが、脆弱性の勧告も無い。止まったまま安定している | `ok` |
| **Stalled** | 保守が細っているが、終了の宣言は無い | `caution` |
| **EOL-Scheduled** | 保守終了の日が告知されているが、まだ来ていない | `caution` |
| **EOL-Effective** | 公式には終わっていないが、HIGH・CRITICAL の脆弱性が直されず、保守もされていない | `replace` |
| **EOL-Confirmed** | 登録所が終了を宣言している (非推奨、取り下げ、放棄、移転) | `replace` |
| **Review Needed** | 判断するデータが足りない。または、人が確かめるべき版の出方をしている | `review` |

判定にかかわらず `replace` になる場合が 2 つあります。1 つは、その版が OSV の悪性パッケージの勧告に載っている場合で、表にはその勧告の ID が出ます。もう 1 つは repo がアーカイブされている場合で、表の判定の後ろに `· archived` が付きます。

判定ごとの細かい規則、判定と一緒に出る注意 (出たばかりの版、新しいパッケージ、登録所に無い名前、npm の管理者のメールのドメイン)、その JSON の項目は [Lifecycle details](docs/usage.md#lifecycle-details) にあります。判定ごとの出力例は [Sample Output](docs/sample-output.md) にあります (どちらも英語)。

## Dependency Diet

`uzomuzo diet` は別の問いに答えます。**どの依存から外すべきか。外すのはどれくらい大変か。** 直接の依存を 1 つずつ見て、外したときに依存の木から消える数、自分のソースコードで使っている量、保守の状態をもとに順位を付けます。

> **試験的な機能です。** diet は報告するだけで、ファイルを書き換えたり依存を外したりはしません。実際には使っている依存を `unused` (使われていない) や `trivial` (外すのが簡単) と出すことがあるので、外す前に確かめてください ([Accuracy](docs/diet.md#accuracy)、英語)。別のバイナリ `uzomuzo-diet` が要ります (「[入れ方](#入れ方)」)。

```bash
trivy fs . --format cyclonedx | uzomuzo diet --sbom - --source .
```

実際の出力の例 ([fastapi/fastapi](https://github.com/fastapi/fastapi)。直接の依存 18 個、間接の依存 35 個、Trivy の SBOM) は、英語版の [Dependency Diet](README.md#dependency-diet) にあります。表の列の意味は次のとおりです。

| 列 | 意味 |
| --- | --- |
| SCORE | 外す優先度 (大きいほど先に外す) |
| EFFORT | 外す手間。trivial (import が 0 か所) / easy / moderate / hard |
| REMOVES | この依存を外すと一緒に消える間接の依存の数 |
| REMAINS | `yes` なら、別の依存を通して木に残る |
| IMPORTS / CALLS | この依存を使っているファイルの数と呼び出しの数。切り離す大変さの目安 |

fastapi の例では、`fastapi-cli` (5 位) を外すと間接の依存が 7 個消え、使っている場所は 1 か所だけです。少ない手間で効果が大きい候補です。逆に `pydantic` (17 位、233 ファイルで使用) は、最初に手を付ける相手ではありません。

diet は [tree-sitter](https://tree-sitter.github.io/) で Go、Python、JavaScript/TypeScript、Java のソースを読みます。点数の付け方、Maven・Gradle での準備、外す作業を計画して進める [Claude Code の skill](claude-skills/) は [Diet Command](docs/diet.md) (英語) にあります。

## ほかのツールとの違い

| できること | Trivy / Syft | OpenSSF Scorecard | endoflife.date | **uzomuzo** |
| --- | --- | --- | --- | --- |
| 既知の脆弱性の検出 | ○ | 一部 | × | 一部 (deps.dev 経由) |
| 1 つの repo の健全性の点数 | × | ○ (17 項目) | × | ○ (Scorecard 経由) |
| **プロジェクトの全依存の保守状態** | × | × | × | **○** |
| **無数にある小さなパッケージの保守終了** | × | × | 約 400 プロジェクト | **複数の手がかりから推定** |
| **人のコミットとボットのコミットの区別** | × | × | 該当なし | **○** |
| **GitHub Actions の健全性** | × | × | × | **○** |
| 保守状態の分け方 | 該当なし | 該当なし | 2 択 (終了か否か) | **7 種類。それぞれにすべきことがある** |
| 一度に調べられる数 | 該当なし | 1 回に 1 repo | 該当なし | **1 回に 5,000 個以上の PURL** |

これらのツールの組み合わせ方は [Landscape Comparison](docs/landscape.md) (英語) にあります。

### 実際に見つけた例

主な OSS を uzomuzo で調べ、見つけたことを各プロジェクトに報告しました。

| プロジェクト | Issue / PR | 見つけたこと |
| --- | --- | --- |
| Grafana | [grafana/grafana#121911](https://github.com/grafana/grafana/issues/121911) | リリースの流れの中で、アーカイブされた Action を使っていた。内部で修正された |
| Vault | [hashicorp/vault#31899](https://github.com/hashicorp/vault/issues/31899) | ACL の層で、アーカイブされた mitchellh のパッケージを 3 つ使っていた |
| Trivy | [aquasecurity/trivy#10484](https://github.com/aquasecurity/trivy/pull/10484) | アーカイブされた go-homedir を、標準ライブラリに置き換えた |
| Next.js | [vercel/next.js#92479](https://github.com/vercel/next.js/discussions/92479) | 非推奨の @vercel/kv から @upstash/redis への移行 |

どれも CVE は 0 件で、脆弱性スキャナーは何も報告していませんでした。20 の主なプロジェクトを調べた結果は [full scan results](docs/case-studies/scan-results-oss-2026-04.md) (英語) にあります。

## ドキュメント

ドキュメントは英語だけです。

| 文書 | 内容 |
| --- | --- |
| [Usage](docs/usage.md) | 入力の種類とオプションの全部、出力の形式、`--fail-on`、設定、ログ |
| [Sample Output](docs/sample-output.md) | 判定ごとの出力例、表の出力、go.mod を読んだときの出力 |
| [Diet Command](docs/diet.md) | 外す順の付け方、精度、SBOM のツール、Claude Code での進め方 |
| [Integration Examples](docs/integration-examples.md) | Trivy・Syft、コンテナ、pull request の注釈、定期実行 |
| [Build Integrity](docs/build-integrity.md) | BUILD の等級の計算方法 |
| [Landscape Comparison](docs/landscape.md) | 問題の全体像と、ほかのツールとの補い合い方 |
| [Library Usage](docs/library-usage.md) | Go のライブラリとしての使い方、独自の保守終了の一覧の組み込み |
| [Data Flow](docs/data-flow.md) | どの API を呼び、どう判定するか |
| [Development Guide](docs/development.md) | ビルド、テスト、プロジェクトの構成、出力例の作り直し |
| [PURL Identity Model](docs/purl-identity-model.md) | パッケージの識別子の解決と重複の除き方 |
| [License Resolution](docs/license-resolution.md) | ライセンスの解決と正規化 |
| [Claude Code Skills](claude-skills/) | LLM を使った保守終了の危険の追跡と、依存を外す作業 |
| [VulnCon 2026 Slides](docs/presentations/vulncon2026.pdf) | FIRST VulnCon 2026 の発表「The CVE Blind Spot」 |

## 名前の由来

**うぞうむぞう**と読みます。日本語の「有象無象」から取りました。

仏教で「有象」は形のあるもの、「無象」は形の無いものを指し、合わせて「有象無象」は、もともと「目に見えるものも見えないものも含めた、世の中のすべて」を意味していました。

今のソフトウェアのサプライチェーンも同じです。見えている直接の依存と、見えていない間接の依存が無数に集まっています。**uzomuzo** は、依存の木のひとつひとつを照らして、その全体を見通せるようにします。

## 作者

[Vuls](https://github.com/future-architect/vuls) (GitHub のスターが 12,000 を超える、OSS の脆弱性スキャナー) の作者 kotakanbe が開発しています。uzomuzo は、起きた脆弱性に対応するスキャンから一歩進んで、**依存の保守状態を前もって管理する**ことを目指しています。

## スポンサー

uzomuzo が役に立ったら、[開発者のスポンサー](https://github.com/sponsors/kotakanbe)になることを考えてみてください。

[![GitHub Sponsors](https://img.shields.io/github/sponsors/kotakanbe?style=for-the-badge&logo=github&label=Sponsor)](https://github.com/sponsors/kotakanbe)

## ライセンス

Apache License 2.0 です。詳しくは [LICENSE](LICENSE) を見てください。
