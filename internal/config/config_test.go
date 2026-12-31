package config

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "angelia.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func load(t *testing.T, path string, env ...string) (*Config, error) {
	t.Helper()
	return Load(context.Background(), Options{Path: path, Environ: env})
}

// AC: defaults work with no file at all.
func TestDefaultsWithoutFile(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8080" || cfg.Database.DSN != "sqlite:///var/lib/angelia/angelia.db" ||
		!reflect.DeepEqual(cfg.Roles, []string{"all"}) || cfg.Log.Level != "info" ||
		cfg.Log.Format != "json" || !strings.HasPrefix(cfg.HTTP.UserAgent, "angelia/") ||
		cfg.Instance.Name != "angelia" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestEmptyFileKeepsDefaults(t *testing.T) {
	cfg, err := load(t, writeFile(t, ""))
	if err != nil || cfg.Listen != ":8080" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestFileOverridesDefaults(t *testing.T) {
	p := writeFile(t, `
listen: 127.0.0.1:9000
instance:
  name: prod.eu-1
database:
  dsn: postgres://u@h/db
roles: [api, worker]
secrets:
  key_file: /run/key
log:
  level: debug
  format: text
http:
  user_agent: test/1
sources:
  github-release:
    base_url: https://api.example.com
    token_env: GH_TOKEN
`)
	cfg, err := load(t, p, "GH_TOKEN=s3cret")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9000" || cfg.Database.DSN != "postgres://u@h/db" ||
		!reflect.DeepEqual(cfg.Roles, []string{"api", "worker"}) || cfg.Secrets.KeyFile != "/run/key" ||
		cfg.Log.Level != "debug" || cfg.Log.Format != "text" || cfg.HTTP.UserAgent != "test/1" ||
		cfg.Instance.Name != "prod.eu-1" {
		t.Fatalf("unexpected: %+v", cfg)
	}
	if cfg.SourceToken("github-release") != "s3cret" {
		t.Fatal("token not read from token_env")
	}
}

// AC: unknown keys are an error with file path and line.
func TestUnknownKeyReportsPathAndLine(t *testing.T) {
	p := writeFile(t, "listen: :1\nbogus: 1\n")
	_, err := load(t, p)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("want path and line 2, got %v", err)
	}
}

func TestUnknownNestedKeyAndTypeError(t *testing.T) {
	p := writeFile(t, "log:\n  levl: debug\nroles: 3\n")
	_, err := load(t, p)
	if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), p) {
		t.Fatalf("got %v", err)
	}
}

func TestMalformedYAML(t *testing.T) {
	p := writeFile(t, "listen: [\n")
	if _, err := load(t, p); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("got %v", err)
	}
}

func TestMissingFileIsError(t *testing.T) {
	if _, err := load(t, filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("expected error")
	}
}

func TestCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Load(ctx, Options{}); err == nil {
		t.Fatal("expected error")
	}
}

// AC: env overrides tested for every key type (string, list, nested, map).
func TestEnvOverrides(t *testing.T) {
	p := writeFile(t, "listen: :1\nsources:\n  github-release:\n    base_url: https://old.example.com\n")
	cfg, err := load(t, p,
		"ANGELIA_LISTEN=:2",
		"ANGELIA_INSTANCE_NAME=env-name",
		"ANGELIA_DATABASE_DSN=sqlite:///tmp/x.db",
		"ANGELIA_ROLES=api, worker",
		"ANGELIA_SECRETS_KEY_FILE=/k",
		"ANGELIA_LOG_LEVEL=warn",
		"ANGELIA_LOG_FORMAT=text",
		"ANGELIA_HTTP_USER_AGENT=ua/2",
		"ANGELIA_SOURCES_GITHUB_RELEASE_BASE_URL=https://new.example.com",
		"ANGELIA_SOURCES_PYPI_BASE_URL=https://pypi.example.com",
		"ANGELIA_SOURCES_PYPI_TOKEN_ENV=PYPI_T",
		"PYPI_T=tok",
	)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":2" || cfg.Database.DSN != "sqlite:///tmp/x.db" ||
		!reflect.DeepEqual(cfg.Roles, []string{"api", "worker"}) || cfg.Secrets.KeyFile != "/k" ||
		cfg.Log.Level != "warn" || cfg.Log.Format != "text" || cfg.HTTP.UserAgent != "ua/2" ||
		cfg.Instance.Name != "env-name" {
		t.Fatalf("unexpected: %+v", cfg)
	}
	if cfg.Sources["github-release"].BaseURL != "https://new.example.com" {
		t.Fatalf("file kind not overridden: %+v", cfg.Sources)
	}
	if cfg.Sources["pypi"].BaseURL != "https://pypi.example.com" || cfg.SourceToken("pypi") != "tok" {
		t.Fatalf("env-only source: %+v", cfg.Sources)
	}
}

func TestEnvBadSourcesKeys(t *testing.T) {
	for _, e := range []string{"ANGELIA_SOURCES__BASE_URL=x", "ANGELIA_SOURCES_PYPI-X_BASE_URL=x"} {
		if _, err := load(t, "", e); err == nil {
			t.Errorf("%s: expected error", e)
		}
	}
}

func TestEnvCanBeInvalid(t *testing.T) {
	if _, err := load(t, "", "ANGELIA_LOG_LEVEL=loud"); err == nil {
		t.Fatal("expected validation error from env value")
	}
}

// AC: tokens are only read from env vars named by token_env, never inline.
func TestInlineTokenRejected(t *testing.T) {
	p := writeFile(t, "sources:\n  pypi:\n    token: abc\n")
	_, err := load(t, p)
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("got %v", err)
	}
}

func TestTokenEnvMustBeVariableName(t *testing.T) {
	p := writeFile(t, "sources:\n  pypi:\n    token_env: my!secret\n")
	_, err := load(t, p)
	if err == nil || !strings.Contains(err.Error(), "not a token") || strings.Contains(err.Error(), "my!secret") {
		t.Fatalf("got %v", err)
	}
}

func TestTokenOnlyFromNamedVariable(t *testing.T) {
	p := writeFile(t, "sources:\n  pypi:\n    token_env: MY_TOK\n")
	cfg, err := load(t, p, "MY_TOK=a", "PYPI_TOKEN=b", "OTHER=c")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SourceToken("pypi") != "a" || cfg.SourceToken("npm") != "" {
		t.Fatal("wrong token resolution")
	}
	cfg, err = load(t, p)
	if err != nil || cfg.SourceToken("pypi") != "" {
		t.Fatalf("unset variable should give empty token: %v", err)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]string{
		"listen":    "listen: nonsense",
		"port":      "listen: ':99999'",
		"dsn":       "database:\n  dsn: /just/a/path",
		"scheme":    "database:\n  dsn: mysql://h/db",
		"roles":     "roles: [boss]",
		"empty":     "roles: []",
		"level":     "log:\n  level: loud",
		"format":    "log:\n  format: xml",
		"ua":        "http:\n  user_agent: ''",
		"base_url":  "sources:\n  pypi:\n    base_url: ftp://x",
		"base_url2": "sources:\n  pypi:\n    base_url: example.com",
		"port0":     "listen: ':0'",
		"allmixed":  "roles: [all, api]",
		"pgnohost":  "database:\n  dsn: postgres:///db",
		"sqlnopath": "database:\n  dsn: sqlite://",
		"instname":  "instance:\n  name: Prod",
		"instempty": "instance:\n  name: ''",
		"instdash":  "instance:\n  name: -a",
		"instlong":  "instance:\n  name: " + strings.Repeat("a", 64),
		"instunder": "instance:\n  name: my_instance",
		"instslash": "instance:\n  name: a/b",
		"badkind":   "sources:\n  Py_PI:\n    base_url: https://x.example.com",
	}
	for name, y := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, writeFile(t, y)); err == nil {
				t.Fatalf("expected error for %q", y)
			}
		})
	}
}

func TestValidationReportsAllProblems(t *testing.T) {
	_, err := load(t, writeFile(t, "listen: bad\nlog:\n  level: loud\n"))
	if err == nil || !strings.Contains(err.Error(), "listen") || !strings.Contains(err.Error(), "log.level") {
		t.Fatalf("got %v", err)
	}
}

func TestTokenEnvValueNeverEchoed(t *testing.T) {
	for _, v := range []string{"ghp_SECRETSECRET123", "pypi-AgEIcHlwaS5vcmc", "npm_abcdef", "my token!secret", "glpat-xyz", "glptt-xyz", "github_pat_11AAA"} {
		_, err := load(t, writeFile(t, "sources:\n  pypi:\n    token_env: '"+v+"'\n"))
		if err == nil {
			t.Fatalf("%q: expected error", v)
		}
		if strings.Contains(err.Error(), v) || strings.Contains(err.Error(), v[:6]) {
			t.Fatalf("error echoes the value: %v", err)
		}
	}
}

func TestMultipleDocumentsRejected(t *testing.T) {
	_, err := load(t, writeFile(t, "listen: :1\n---\nlisten: :2\n"))
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("got %v", err)
	}
}

func TestReservedPrefixDoesNotBreakLoad(t *testing.T) {
	// An ANGELIA_SOURCES_ variable that is not a config key is ignored.
	p := writeFile(t, "sources:\n  github-release:\n    token_env: GH_TOKEN_FOR_ANGELIA\n")
	cfg, err := load(t, p, "ANGELIA_SOURCES_GITHUB_TOKEN=other", "GH_TOKEN_FOR_ANGELIA=tok")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SourceToken("github-release") != "tok" {
		t.Fatal("token not resolved")
	}
}

// SR3 (#75 review): no token_env may name an ANGELIA_ variable, which
// would send the instance's own settings, such as the secrets key, as a
// token.
func TestTokenEnvRefusesReservedPrefix(t *testing.T) {
	for _, name := range []string{"ANGELIA_SECRETS_KEY", "ANGELIA_SOURCES_GITHUB_TOKEN"} {
		p := writeFile(t, "sources:\n  github-release:\n    token_env: "+name+"\n")
		_, err := load(t, p, name+"=x")
		if err == nil || !strings.Contains(err.Error(), "sources.github-release.token_env: names starting with ANGELIA_ are always refused") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !ReservedEnvName("ANGELIA_X") || ReservedEnvName("X_ANGELIA_") || ReservedEnvName("angelia_x") {
		t.Error("ReservedEnvName")
	}
}

func TestEnvKindIsNormalisedDeterministically(t *testing.T) {
	cfg, err := load(t, "", "ANGELIA_SOURCES_GITHUB_RELEASE_BASE_URL=https://a.example.com")
	if err != nil || cfg.Sources["github-release"].BaseURL != "https://a.example.com" {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
}

func TestBaseURLCredentialsRejectedAndNotPrinted(t *testing.T) {
	_, err := load(t, writeFile(t, "sources:\n  pypi:\n    base_url: https://user:hunter2@example.com\n"))
	if err == nil || !strings.Contains(err.Error(), "credentials not allowed") || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("got %v", err)
	}
	_, err = load(t, writeFile(t, "sources:\n  pypi:\n    base_url: 'ftp://hunter2'\n"))
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("got %v", err)
	}
}

func TestUnsetTokenEnvWarns(t *testing.T) {
	p := writeFile(t, "sources:\n  pypi:\n    token_env: MY_TOK\n")
	cfg, err := load(t, p, "MY_TOK=")
	if err != nil {
		t.Fatal(err)
	}
	w := cfg.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "MY_TOK") || !strings.Contains(w[0], "pypi") {
		t.Fatalf("warnings=%v", w)
	}
	cfg, _ = load(t, p, "MY_TOK=x")
	if len(cfg.Warnings()) != 0 {
		t.Fatal("unexpected warning")
	}
}

func TestTokensDoNotLeakInFormatting(t *testing.T) {
	p := writeFile(t, "sources:\n  pypi:\n    token_env: MY_TOK\n")
	cfg, err := load(t, p, "MY_TOK=sup3rs3cret")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, cfg); strings.Contains(out, "sup3rs3cret") {
			t.Fatalf("%s leaks: %s", f, out)
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("cfg", "tokens", cfg.Tokens, "tok", cfg.Tokens["pypi"])
	if strings.Contains(buf.String(), "sup3rs3cret") || !strings.Contains(buf.String(), "[REDACTED]") {
		t.Fatalf("slog leaks: %s", buf.String())
	}
	if cfg.SourceToken("pypi") != "sup3rs3cret" {
		t.Fatal("SourceToken must still return the value")
	}
}

func TestRolesDedupe(t *testing.T) {
	cfg, err := load(t, "", "ANGELIA_ROLES=api,worker,api")
	if err != nil || !reflect.DeepEqual(cfg.Roles, []string{"api", "worker"}) {
		t.Fatalf("cfg=%v err=%v", cfg, err)
	}
}

func TestUnknownKeyMessageHasNoGoTypeNames(t *testing.T) {
	_, err := load(t, writeFile(t, "bogus: 1\n"))
	if err == nil || !strings.Contains(err.Error(), `unknown key "bogus"`) || strings.Contains(err.Error(), "config.Config") {
		t.Fatalf("got %v", err)
	}
}

// AC: instance.name accepts the envelope pattern ^[a-z0-9][a-z0-9.-]{0,62}$.
func TestInstanceNameValid(t *testing.T) {
	for _, n := range []string{"a", "0", "my-instance", "a.b-c", "9x", strings.Repeat("a", 63)} {
		t.Run(n, func(t *testing.T) {
			cfg, err := load(t, "", "ANGELIA_INSTANCE_NAME="+n)
			if err != nil || cfg.Instance.Name != n {
				t.Fatalf("name=%q cfg=%+v err=%v", n, cfg, err)
			}
		})
	}
}

// AC: an invalid instance.name gives a clear error naming the key and the pattern.
func TestInstanceNameInvalidMessage(t *testing.T) {
	for _, n := range []string{"", "Prod", ".a", "-a", "a b", "a_b", "a/b", "a\n", strings.Repeat("a", 64)} {
		t.Run(n, func(t *testing.T) {
			_, err := load(t, "", "ANGELIA_INSTANCE_NAME="+n)
			if err == nil || !strings.Contains(err.Error(), "instance.name") ||
				!strings.Contains(err.Error(), `^[a-z0-9][a-z0-9.-]{0,62}$`) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

// api.allowed_env: exact names, empty by default, ANGELIA_* always refused.
func TestAPIAllowedEnv(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil || len(cfg.API.AllowedEnv) != 0 || cfg.API.AllowsEnv("CI_WEBHOOK_SECRET") {
		t.Fatalf("default: %+v %v", cfg.API, err)
	}
	cfg, err = load(t, writeFile(t, "api:\n  allowed_env: [CI_WEBHOOK_SECRET, SLACK_URL]\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"CI_WEBHOOK_SECRET": true, "SLACK_URL": true, "CI_WEBHOOK": false, "ci_webhook_secret": false} {
		if got := cfg.API.AllowsEnv(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if (API{AllowedEnv: []string{"ANGELIA_DATABASE_DSN"}}).AllowsEnv("ANGELIA_DATABASE_DSN") {
		t.Error("an ANGELIA_ name is allowed")
	}
	for _, y := range []string{"api:\n  allowed_env: [ANGELIA_TOKEN]\n", "api:\n  allowed_env: ['a b']\n"} {
		if _, err := load(t, writeFile(t, y)); err == nil || !strings.Contains(err.Error(), "api.allowed_env[0]") {
			t.Errorf("%q: %v", y, err)
		}
	}
}

// api.max_watches: 1000 by default, 0 = no cap, negative refused.
func TestAPIMaxWatches(t *testing.T) {
	for y, want := range map[string]WatchLimit{
		"":                                 1000,
		"api: {}\n":                        1000,
		"api:\n":                           1000,
		"api:\n  max_watches:\n":           1000,
		"api:\n  allowed_env: [A]\n":       1000,
		"api:\n  max_watches: 0\n":         0,
		"api:\n  max_watches: 5\n":         5,
		"api:\n  max_watches: 100000000\n": 100000000,
	} {
		path := ""
		if y != "" {
			path = writeFile(t, y)
		}
		cfg, err := load(t, path)
		if err != nil || cfg.API.MaxWatches != want {
			t.Errorf("%q: %v, want max_watches %d", y, err, want)
		}
	}
	for y, want := range map[string]string{
		"api:\n  max_watches: -1\n":   "api.max_watches",
		"api:\n  max_watches: many\n": "api.max_watches: must be an integer",
		"api:\n  max_watches: -0.5\n": "api.max_watches: must be an integer",
		"api:\n  max_watches: 0.5\n":  "api.max_watches: must be an integer",
		"api:\n  max_watches: 1.9\n":  "api.max_watches: must be an integer",
	} {
		_, err := load(t, writeFile(t, y))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", y, err)
		}
	}
}

// api.bootstrap_token_file (ADR 0030 T4): a path from YAML or
// ANGELIA_API_BOOTSTRAP_TOKEN_FILE, never the token itself, which is refused
// without being echoed.
func TestAPIBootstrapTokenFile(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil || cfg.API.BootstrapTokenFile != "" {
		t.Fatalf("default: %+v %v", cfg.API, err)
	}
	cfg, err = load(t, writeFile(t, "api:\n  bootstrap_token_file: /run/secrets/angelia-bootstrap\n"))
	if err != nil || cfg.API.BootstrapTokenFile != "/run/secrets/angelia-bootstrap" {
		t.Fatalf("yaml: %+v %v", cfg.API, err)
	}
	cfg, err = load(t, writeFile(t, "api:\n  bootstrap_token_file: /a\n"), "ANGELIA_API_BOOTSTRAP_TOKEN_FILE=/b")
	if err != nil || cfg.API.BootstrapTokenFile != "/b" {
		t.Fatalf("env: %+v %v", cfg.API, err)
	}
	const tok = "ang_01JCZ8W3T6Q9N2H4K7M5R0V8XA_" + "fakefakefakefakefakefakefakefakefakefakefakefakefake" + "7qt7acq"
	_, err = load(t, "", "ANGELIA_API_BOOTSTRAP_TOKEN_FILE="+tok)
	if err == nil || !strings.Contains(err.Error(), "api.bootstrap_token_file: holds a token") || strings.Contains(err.Error(), "fakefake") {
		t.Fatalf("inline token: %v", err)
	}
	_, err = load(t, "", "ANGELIA_API_BOOTSTRAP_TOKEN_FILE=/a\nb")
	if err == nil || !strings.Contains(err.Error(), "single-line") {
		t.Fatalf("two lines: %v", err)
	}
}

// ADR 0023 decided question 4: http.allow_networks and
// http.allow_http_hosts, shared by sources and sinks.
func TestHTTPAllowlists(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil || len(cfg.HTTP.AllowNetworks) != 0 || len(cfg.HTTP.AllowHTTPHosts) != 0 || len(cfg.HTTP.AllowPrefixes()) != 0 {
		t.Fatalf("default: %+v %v", cfg.HTTP, err)
	}
	cfg, err = load(t, writeFile(t, "http:\n  allow_networks: [10.1.2.3/8, 'fd00::/8']\n  allow_http_hosts: [hooks.lan, 10.0.0.7]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.HTTP.AllowPrefixes(); len(p) != 2 || p[0].String() != "10.0.0.0/8" || p[1].String() != "fd00::/8" {
		t.Errorf("prefixes %v", p)
	}
	if !reflect.DeepEqual(cfg.HTTP.AllowHTTPHosts, []string{"hooks.lan", "10.0.0.7"}) {
		t.Errorf("hosts %v", cfg.HTTP.AllowHTTPHosts)
	}
	cfg, err = load(t, "", "ANGELIA_HTTP_ALLOW_NETWORKS=192.168.0.0/16, 127.0.0.1/32", "ANGELIA_HTTP_ALLOW_HTTP_HOSTS=a.lan,b.lan")
	if err != nil || len(cfg.HTTP.AllowPrefixes()) != 2 || len(cfg.HTTP.AllowHTTPHosts) != 2 {
		t.Fatalf("env: %+v %v", cfg.HTTP, err)
	}
	for _, y := range []string{
		"http:\n  allow_networks: [10.0.0.1]\n", "http:\n  allow_networks: [example.com/8]\n",
		"http:\n  allow_networks: ['::ffff:10.0.0.0/104']\n",
		"http:\n  allow_http_hosts: ['http://hooks.lan']\n", "http:\n  allow_http_hosts: ['hooks.lan:8080']\n",
		"http:\n  allow_http_hosts: [Hooks.LAN]\n", "http:\n  allow_http_hosts: ['']\n",
	} {
		if _, err := load(t, writeFile(t, y)); err == nil || !strings.Contains(err.Error(), "[0]") {
			t.Errorf("%q: %v", y, err)
		}
	}
	cfg, err = load(t, writeFile(t, "http:\n  allow_networks: [0.0.0.0/0]\n"))
	if err != nil || len(cfg.Warnings()) != 1 || !strings.Contains(cfg.Warnings()[0], "SSRF guard is off") {
		t.Errorf("/0: %v %v", cfg.Warnings(), err)
	}
}

// D105 (ADR 0040): http.allow_private_hosts, from the file or from
// ANGELIA_HTTP_ALLOW_PRIVATE_HOSTS, holds exact lower-case host names; a bad
// entry fails with its index.
func TestHTTPAllowPrivateHosts(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil || len(cfg.HTTP.AllowPrivateHosts) != 0 {
		t.Fatalf("default: %v %v", cfg.HTTP.AllowPrivateHosts, err)
	}
	cfg, err = load(t, writeFile(t, "http:\n  allow_private_hosts: [registry.lan, nexus.corp.example, localhost, a-1.b]\n"))
	if err != nil || !reflect.DeepEqual(cfg.HTTP.AllowPrivateHosts, []string{"registry.lan", "nexus.corp.example", "localhost", "a-1.b"}) {
		t.Fatalf("file: %v %v", cfg.HTTP.AllowPrivateHosts, err)
	}
	cfg, err = load(t, writeFile(t, "http:\n  allow_private_hosts: [file.lan]\n"), "ANGELIA_HTTP_ALLOW_PRIVATE_HOSTS=a.lan, b.lan")
	if err != nil || !reflect.DeepEqual(cfg.HTTP.AllowPrivateHosts, []string{"a.lan", "b.lan"}) {
		t.Fatalf("env: %v %v", cfg.HTTP.AllowPrivateHosts, err)
	}
	label := strings.Repeat("a", 63)
	long253 := label + "." + label + "." + label + "." + strings.Repeat("b", 61) // 253 characters
	long254 := long253 + "c"
	if cfg, err := load(t, writeFile(t, "http:\n  allow_private_hosts: ["+long253+"]\n")); err != nil || len(cfg.HTTP.AllowPrivateHosts) != 1 {
		t.Errorf("253 characters: %v", err)
	}
	many := make([]string, 65)
	for i := range many {
		many[i] = fmt.Sprintf("h%d.lan", i)
	}
	cases := map[string]struct{ yaml, want string }{
		"upper case":      {"[Registry.LAN]", `[0] "Registry.LAN": must be a lower-case host name`},
		"wildcard":        {"['*.lan']", `[0] "*.lan"`},
		"port":            {"['registry.lan:8080']", `[0] "registry.lan:8080"`},
		"scheme":          {"['https://registry.lan']", `[0] "https://registry.lan"`},
		"trailing dot":    {"['registry.lan.']", `[0] "registry.lan."`},
		"empty":           {"['']", `[0] ""`},
		"IPv4 literal":    {"[10.0.0.5]", `[0] "10.0.0.5": an IP address; use http.allow_networks`},
		"IPv6 literal":    {"['fd00::1']", `[0] "fd00::1"`},
		"numeric IPv4":    {"['2130706433']", `[0] "2130706433": an IP address`},
		"hex IPv4":        {"['0x7f000001']", `[0] "0x7f000001": an IP address`},
		"short IPv4":      {"['127.1']", `[0] "127.1": an IP address`},
		"duplicate":       {"[a.lan, b.lan, a.lan]", `[2] "a.lan": listed twice`},
		"too many":        {"[" + strings.Join(many, ", ") + "]", "http.allow_private_hosts: at most 64 entries, got 65"},
		"second is bad":   {"[a.lan, 'b lan']", `[1] "b lan"`},
		"underscore name": {"[my_host.lan]", `[0] "my_host.lan"`},
		"non-ASCII":       {"['bücher.lan']", `[0] "bücher.lan": must be ASCII`},
		"Kelvin sign":     {"['\u212aube.lan']", "[0] \"\u212aube.lan\": must be ASCII"},
		"too long":        {"[" + long254 + "]", `[0] "` + long254 + `": longer than 253 characters`},
	}
	for name, tc := range cases {
		_, err := load(t, writeFile(t, "http:\n  allow_private_hosts: "+tc.yaml+"\n"))
		if err == nil || !strings.Contains(err.Error(), "http.allow_private_hosts") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	if _, err := load(t, "", "ANGELIA_HTTP_ALLOW_PRIVATE_HOSTS=ok.lan,10.0.0.1"); err == nil || !strings.Contains(err.Error(), `http.allow_private_hosts[1] "10.0.0.1"`) {
		t.Errorf("env with an IP: %v", err)
	}
}

// TestLooksLikeTokenAPIToken: an Angelia API token (ADR 0030 T1) is refused
// wherever it appears in a value, but a bare "ang_" prefix is not: ordinary
// names such as "ang_team" stay allowed (ADR 0030 T9).
func TestLooksLikeTokenAPIToken(t *testing.T) {
	// The spec's example token: the right shape, not a real token.
	const tok = "ang_01JCZ8W3T6Q9N2H4K7M5R0V8XA_" +
		"fakefakefakefakefakefakefakefakefakefakefakefakefake" + "7qt7acq"
	for _, v := range []string{tok, "Bearer " + tok, "x/" + tok + "/y", tok + "\n", "a-" + tok} {
		if !LooksLikeToken(v) {
			t.Errorf("LooksLikeToken(%.40q...) = false", v)
		}
	}
	for _, v := range []string{
		"ang_team", "ang_", "ANG_TEAM", "ang_01JCZ8W3T6Q9N2H4K7M5R0V8XA",
		tok[:len(tok)-1],     // one character short
		tok + "x",            // a word character after it
		"x" + tok,            // a word character before it
		strings.ToLower(tok), // the id must be upper case
		strings.Replace(tok, "ang_0", "ang_8", 1), // the first id character is 0-7
		strings.Replace(tok, "fake", "FAKE", 1),   // the secret must be lower case
	} {
		if LooksLikeToken(v) {
			t.Errorf("LooksLikeToken(%q) = true", v)
		}
	}
}
