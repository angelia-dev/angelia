package config

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/angelia-dev/angelia/internal/apitoken/format"
	"github.com/angelia-dev/angelia/internal/buildinfo"
	"github.com/angelia-dev/angelia/internal/netguard"
	"github.com/angelia-dev/angelia/internal/secrets"
)

// Defaults for keys that are not set anywhere.
const (
	DefaultInstance  = "angelia"
	DefaultListen    = ":8080"
	DefaultDSN       = "sqlite:///var/lib/angelia/angelia.db"
	DefaultLogLevel  = "info"
	DefaultLogFormat = "json"
	// DefaultDataDir is the data directory when database.dsn is not a
	// sqlite file (whose directory is the data directory otherwise).
	DefaultDataDir = "/var/lib/angelia"
	envPrefix      = "ANGELIA_"
)

// Valid roles, matching `angelia serve --roles`.
var validRoles = map[string]bool{"all": true, "api": true, "scheduler": true, "worker": true, "dispatcher": true}

// MaxAllowPrivateHosts is the most entries http.allow_private_hosts takes.
const MaxAllowPrivateHosts = 64

// maxHostNameLen is the longest DNS name, without a trailing dot (RFC 1035).
const maxHostNameLen = 253

// maxKindLen is the longest source name or kind: the API's Kind pattern
// (^[a-z0-9][a-z0-9-]{0,62}$) allows 63 characters.
const maxKindLen = 63

var (
	envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	kindRE    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// hostRE is a lower-case DNS name or IPv4 address (http.allow_http_hosts;
	// http.allow_private_hosts refuses the addresses separately).
	hostRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	unknownRE = regexp.MustCompile(`^(line \d+): field (\S+) not found in type .*$`)
	// instanceRE is the <instance> part of the CloudEvents source
	// angelia://<instance>/watches/<watch_id> (spec envelope profile v1).
	instanceRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)
	tokenStart = []string{"ghp_", "gho_", "ghs_", "github_pat_", "glpat-", "glptt-", "npm_", "pypi-", "whsec_"}
)

// secret holds a credential: a [secrets.Value], which prints as [REDACTED]
// with every fmt verb, in slog and in JSON, so a Config can be logged
// safely. Use reveal to read it.
type secret = secrets.Value

func newSecret(s string) secret { return secrets.NewValueString(s) }

func reveal(s secret) string { return string(s.Reveal()) }

// Config is the typed instance configuration. Create it with Load or Default.
type Config struct {
	Instance Instance          `yaml:"instance"`
	Listen   string            `yaml:"listen"`
	Metrics  Metrics           `yaml:"metrics"`
	Roles    []string          `yaml:"roles"`
	Database Database          `yaml:"database"`
	Secrets  Secrets           `yaml:"secrets"`
	Log      Log               `yaml:"log"`
	HTTP     HTTP              `yaml:"http"`
	Sources  map[string]Source `yaml:"sources"`
	API      API               `yaml:"api"`
	History  History           `yaml:"history"`
	// UI is the admin web UI (ADR 0033); see ui.go.
	UI UI `yaml:"ui"`
	// Exec defines the commands exec sinks may run (ADR 0042); see exec.go.
	Exec Exec `yaml:"exec"`
	// PluginsDir holds one folder per installed plugin,
	// <plugins_dir>/<kind>/ with manifest.json, plugin.wasm and grants.yaml
	// (ADR 0025); read it with LoadPlugins. Load sets it to
	// <data dir>/plugins when it is not configured.
	PluginsDir string `yaml:"plugins_dir"`

	// Tokens holds the values read from each source's token_env variable,
	// keyed by source name. It is not part of the file format; use SourceToken.
	Tokens   map[string]secret `yaml:"-"`
	warnings []string
	// pluginsDirDefault is true when PluginsDir was not configured.
	pluginsDirDefault bool
}

// fileConfig is the instance file: the Config plus the keys that moved
// out of it and are rejected with a pointer to their new place.
type fileConfig struct {
	Config `yaml:",inline"`
	// Plugins is the plugins.<kind> map of #145, moved to
	// <plugins_dir>/<kind>/grants.yaml (ADR 0025).
	Plugins yaml.Node `yaml:"plugins"`
}

// Instance identifies this Angelia instance. Name is the <instance> part of
// the CloudEvents source attribute angelia://<instance>/watches/<watch_id>.
type Instance struct {
	Name string `yaml:"name"`
}

// Metrics configures the Prometheus endpoint (ADR 0019).
type Metrics struct {
	// Listen is the host:port of a separate server that serves only
	// /metrics; the main address then answers 404 for it. Empty: /metrics
	// is served on Listen. Env ANGELIA_METRICS_LISTEN.
	Listen string `yaml:"listen"`
}

// Database configures the store.
type Database struct {
	DSN string `yaml:"dsn"`
}

// SQLitePath returns the database file of a sqlite DSN (sqlite:///abs/path.db;
// the scheme is case-insensitive). A DSN with a host, such as
// sqlite://./data/a.db, is rejected: the host would be silently dropped.
func (d Database) SQLitePath() (string, error) {
	u, err := url.Parse(d.DSN)
	if err != nil || !strings.EqualFold(u.Scheme, "sqlite") {
		return "", errors.New("database.dsn is not a sqlite DSN")
	}
	if u.Host != "" {
		return "", errors.New("database.dsn: a sqlite DSN has no host; write sqlite:///absolute/path.db (three slashes) for an absolute path")
	}
	if u.Path == "" {
		return "", errors.New("database.dsn: sqlite DSN needs a file path, e.g. sqlite:///var/lib/angelia/angelia.db")
	}
	return u.Path, nil
}

// Secrets configures the master keys of the stored secrets (ADR 0024 §4).
type Secrets struct {
	// KeyFile holds the primary key: the standard base64 encoding of 32
	// random bytes (`angelia secrets keygen`). Env ANGELIA_SECRETS_KEY_FILE.
	KeyFile string `yaml:"key_file"`
	// PreviousKeyFiles hold keys used only to decrypt, during a rotation
	// and to read restored backups. Env ANGELIA_SECRETS_PREVIOUS_KEY_FILES
	// (comma-separated).
	PreviousKeyFiles []string `yaml:"previous_key_files"`
	// Key is the primary key inline, from ANGELIA_SECRETS_KEY, for
	// platforms that only inject environment variables. It is not part of
	// the file format; setting it together with KeyFile is an error.
	Key secret `yaml:"-"`
}

// KeyEnv is the environment variable that holds the primary key inline.
// `angelia serve` unsets it once read (ADR 0024 §4).
const KeyEnv = envPrefix + "SECRETS_KEY"

// KeyConfig returns where the keys come from, for secrets.LoadKeyring.
func (s Secrets) KeyConfig() secrets.KeyConfig {
	return secrets.KeyConfig{KeyFile: s.KeyFile, Key: s.Key, PreviousKeyFiles: slices.Clone(s.PreviousKeyFiles)}
}

// Log configures logging.
type Log struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// HTTP configures outgoing HTTP requests, of sources and sinks alike, and
// (TrustedProxies) how incoming ones are attributed to a client.
type HTTP struct {
	UserAgent string `yaml:"user_agent"`
	// AllowNetworks lists CIDR prefixes the SSRF guard accepts although
	// they are private, loopback, link-local or otherwise reserved (ADR 0023
	// section 5). Empty by default. Only the instance configuration sets
	// it: the watch file and the API cannot widen it.
	AllowNetworks []string `yaml:"allow_networks"`
	// AllowPrivateHosts lists host names (exact, lower case, no wildcard,
	// at most MaxAllowPrivateHosts) that may resolve to loopback, private
	// and CGNAT addresses: the SSRF guard accepts those for a hop to a
	// listed name, at the URL check and at dial time, and still refuses
	// link-local and the metadata addresses (ADR 0040). Empty by default.
	// Env ANGELIA_HTTP_ALLOW_PRIVATE_HOSTS. Like AllowNetworks, only the
	// instance configuration sets it.
	AllowPrivateHosts []string `yaml:"allow_private_hosts"`
	// AllowHTTPHosts lists host names a webhook may reach over plain
	// http:// (decision D12). Empty by default: https only.
	AllowHTTPHosts []string `yaml:"allow_http_hosts"`
	// CAFile is a PEM file of certificate authorities added to the system
	// roots for every outgoing HTTPS request, for registries behind a
	// private CA. Env ANGELIA_HTTP_CA_FILE. Read by LoadCAPool.
	CAFile string `yaml:"ca_file"`
	// HostLimits sets per-host rate limits for netguard (ADR 0027). Only
	// the instance configuration sets it, and there is no environment
	// override.
	HostLimits HostLimits `yaml:"host_limits"`
	// TrustedProxies lists the reverse proxies in front of the listen
	// address, as CIDR prefixes or single IP addresses: X-Forwarded-For is
	// read only from them (ADR 0047). Empty by default: the client is the
	// TCP peer. Env ANGELIA_HTTP_TRUSTED_PROXIES.
	TrustedProxies []string `yaml:"trusted_proxies"`
}

// LoadCAPool returns the system roots plus the certificates of CAFile, or
// nil when CAFile is empty (the transport then uses the system roots). It
// fails when the file cannot be read or holds no certificate.
func (h HTTP) LoadCAPool() (*x509.CertPool, error) {
	if h.CAFile == "" {
		return nil, nil
	}
	pem, err := os.ReadFile(h.CAFile)
	if err != nil {
		return nil, fmt.Errorf("http.ca_file: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err == nil && pool == nil {
		err = errors.New("no system pool")
	}
	if err != nil {
		// Falling back to the file alone would break every public registry
		// and webhook with a confusing certificate error.
		return nil, fmt.Errorf("http.ca_file: cannot load the system root certificates to extend: %w", err)
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("http.ca_file %s: no PEM certificate found", h.CAFile)
	}
	return pool, nil
}

// AllowPrefixes returns AllowNetworks parsed, for netguard.Config.Allow.
// Validate has checked every entry; an invalid one is skipped.
func (h HTTP) AllowPrefixes() []netip.Prefix {
	out := make([]netip.Prefix, 0, len(h.AllowNetworks))
	for _, n := range h.AllowNetworks {
		if p, err := netip.ParsePrefix(n); err == nil {
			out = append(out, p.Masked())
		}
	}
	return out
}

// TrustedProxyPrefixes returns TrustedProxies parsed, a single address as a
// prefix of its full length. Validate has checked every entry; an invalid
// one is skipped.
func (h HTTP) TrustedProxyPrefixes() []netip.Prefix {
	out := make([]netip.Prefix, 0, len(h.TrustedProxies))
	for _, n := range h.TrustedProxies {
		if p, err := parseTrustedProxy(n); err == nil {
			out = append(out, p)
		}
	}
	return out
}

func parseTrustedProxy(s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		a, aerr := netip.ParseAddr(s)
		if aerr != nil || a.Zone() != "" {
			return netip.Prefix{}, errors.New("must be a CIDR prefix such as 10.0.0.0/8 or fd00::/8, or an IP address without zone or port")
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if p.Addr().Is4In6() {
		// Client addresses are compared in IPv4 form (authlimit.Proxies).
		return netip.Prefix{}, errors.New("write an IPv4-mapped address in IPv4 form, such as 10.0.0.0/8")
	}
	return p.Masked(), nil
}

// API configures the REST API.
type API struct {
	// AllowedEnv lists the environment variables a *_env key set through the
	// API may name (spec docs/api.md decision 25): exact names, empty by
	// default, so the API cannot name any. Names starting with ANGELIA_ are
	// always refused.
	AllowedEnv []string `yaml:"allowed_env"`
	// BootstrapTokenFile names a file holding one API token (ADR 0030 T4).
	// The api role stores it as an admin token named "bootstrap" when the
	// token table has never held a row. There is no inline form: the key
	// names a file, never the token.
	BootstrapTokenFile string `yaml:"bootstrap_token_file"`
	// MaxWatches caps the watches of the instance (spec docs/api.md decision
	// 65): a PUT that would create one at or above it gets 409
	// watch-limit-reached. Watches of the watch file count, and are never
	// refused. 0 means no cap; the default is DefaultMaxWatches.
	MaxWatches WatchLimit `yaml:"max_watches"`
}

// DefaultMaxWatches is api.max_watches when the file does not set it.
const DefaultMaxWatches = 1000

// WatchLimit is an integer that refuses a YAML float or string: yaml.v3
// would truncate max_watches: 0.5 to 0, which means no cap.
type WatchLimit int

// UnmarshalYAML implements yaml.Unmarshaler. yaml.v3 does not call it for
// null, which keeps the default.
func (l *WatchLimit) UnmarshalYAML(n *yaml.Node) error {
	var v int
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" || n.Decode(&v) != nil {
		return fmt.Errorf("line %d: api.max_watches: must be an integer", n.Line)
	}
	*l = WatchLimit(v)
	return nil
}

// AllowsEnv reports whether a *_env key written through the API may name the
// environment variable name.
func (a API) AllowsEnv(name string) bool {
	return !ReservedEnvName(name) && slices.Contains(a.AllowedEnv, name)
}

// Source configures one source: a built-in kind (the key is the kind) or a
// named instance of one (Kind is set). There is deliberately no token field:
// the token is read from the environment variable named by TokenEnv.
type Source struct {
	// Kind selects the implementation of a named instance, such as
	// sources.npm-internal.kind: npm. Empty: the key is the kind. A watch
	// selects an instance by its key; events keep the kind.
	Kind     string `yaml:"kind"`
	BaseURL  string `yaml:"base_url"`
	TokenEnv string `yaml:"token_env"`
	// Auth names the stored secrets that authenticate requests to BaseURL
	// (private registries and mirrors, ADR 0024 amendment of #111).
	Auth SourceAuth `yaml:"auth"`
	// API selects the HTTP API of a pypi source: "json" (the default, the
	// PyPI JSON API) or "simple" (the Simple API of PEP 503 and PEP 691, which
	// pypiserver serves). Other kinds refuse it.
	API string `yaml:"api"`
}

const (
	pypiKind = "pypi"
	ociKind  = "oci"
)

// Source API values of a pypi source (sources.<name>.api).
const (
	SourceAPIJSON   = "json"
	SourceAPISimple = "simple"
)

// credentialKinds are the source kinds that send token_env or auth.
var credentialKinds = []string{"github-release", "github-tag", "gitlab-release", "go-proxy", "maven", "npm", "oci", "pypi"}

// urlKinds are the source kinds whose URL is a watch coordinate (ADR 0038):
// they take no key under sources.<kind> and no named instance (#97 D57).
var urlKinds = []string{"http-json", "http-regex"}

// SendsCredential reports whether the built-in source of kind sends
// token_env or auth.
func SendsCredential(kind string) bool { return slices.Contains(credentialKinds, kind) }

// Source authentication types.
const (
	AuthBearer       = "bearer"
	AuthBasic        = "basic"
	AuthNPMAuthToken = "npm_auth_token" //nolint:gosec // G101: the name of an authentication type
)

// SourceAuth is the credential of a source, by reference: the values are
// stored secrets (secrets.Resolver), never written here.
type SourceAuth struct {
	// Type is bearer (default), basic or npm_auth_token (the same
	// Authorization: Bearer header as bearer, named as npm's _authToken).
	Type string `yaml:"type"`
	// TokenRef names the stored secret that holds the token (bearer,
	// npm_auth_token).
	TokenRef string `yaml:"token_ref"`
	// Username is the basic-auth user name; it is not secret.
	Username string `yaml:"username"`
	// PasswordRef names the stored secret that holds the basic-auth
	// password.
	PasswordRef string `yaml:"password_ref"`
}

// IsZero reports whether no credential is configured.
func (a SourceAuth) IsZero() bool { return a == SourceAuth{} }

// EffectiveType returns Type, bearer when empty.
func (a SourceAuth) EffectiveType() string {
	if a.Type == "" {
		return AuthBearer
	}
	return a.Type
}

// Default returns the configuration used when nothing is configured.
func Default() *Config {
	return &Config{
		Instance:   Instance{Name: DefaultInstance},
		Listen:     DefaultListen,
		Roles:      []string{"all"},
		Database:   Database{DSN: DefaultDSN},
		Log:        Log{Level: DefaultLogLevel, Format: DefaultLogFormat},
		HTTP:       HTTP{UserAgent: "angelia/" + buildinfo.Version()},
		Sources:    map[string]Source{},
		PluginsDir: defaultPluginsDir(DefaultDSN),
		Tokens:     map[string]secret{},
		UI:         UI{Session: UISession{IdleTimeout: DefaultUIIdleTimeout, MaxLifetime: DefaultUIMaxLifetime}},
		History:    History{Retention: Retention{Duration: DefaultHistoryRetention}},
		API:        API{MaxWatches: DefaultMaxWatches},

		pluginsDirDefault: true,
	}
}

// PluginsDirIsDefault reports whether PluginsDir is the default, not set
// in the file or the environment.
func (c *Config) PluginsDirIsDefault() bool { return c.pluginsDirDefault }

// defaultPluginsDir is <data dir>/plugins: the data directory is the
// directory of a sqlite database file, else DefaultDataDir.
func defaultPluginsDir(dsn string) string {
	if p, err := (Database{DSN: dsn}).SQLitePath(); err == nil {
		return filepath.Join(filepath.Dir(p), "plugins")
	}
	return filepath.Join(DefaultDataDir, "plugins")
}

// Options controls Load.
type Options struct {
	// Path of the YAML file. Empty means no file; a non-empty path must exist.
	Path string
	// Environ is the environment as "KEY=value" pairs, like os.Environ.
	Environ []string
}

// Load builds the configuration from defaults, the optional file and the
// environment, then validates it. Errors name the file and line when known.
func Load(ctx context.Context, opts Options) (*Config, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}
	cfg := Default()
	cfg.PluginsDir = ""
	var moved *movedKey
	if opts.Path != "" {
		data, err := os.ReadFile(opts.Path)
		if err != nil {
			return nil, fmt.Errorf("read config file: %w", err)
		}
		if moved, err = decode(data, opts.Path, cfg); err != nil {
			return nil, err
		}
	}
	env := environMap(opts.Environ)
	if err := applyEnv(cfg, env); err != nil {
		return nil, err
	}
	cfg.pluginsDirDefault = cfg.PluginsDir == ""
	if cfg.pluginsDirDefault {
		cfg.PluginsDir = defaultPluginsDir(cfg.Database.DSN)
	} else if filepath.IsAbs(cfg.PluginsDir) {
		cfg.PluginsDir = filepath.Clean(cfg.PluginsDir)
	}
	if moved != nil {
		return nil, pluginsMovedError(opts.Path, moved, cfg.PluginsDir)
	}
	cfg.Roles = dedupe(cfg.Roles)
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	cfg.resolveTokens(env)
	cfg.warnings = append(cfg.warnings, cfg.UI.resolve(env)...)
	return cfg, nil
}

// movedKey is a plugins key found in the instance file.
type movedKey struct {
	line  int
	kinds []string
}

// decode reads the instance file into cfg. It returns the plugins key,
// which moved to the plugin folders, so that Load can name the new
// location once plugins_dir is known.
func decode(data []byte, path string, cfg *Config) (*movedKey, error) {
	if line, key := inlineClientSecret(data); line != 0 {
		// Never echoed: the value is a credential put in the wrong place.
		return nil, fmt.Errorf("%s: line %d: %s.client_secret: an inline client secret is refused; put it in an environment variable named by %s.client_secret_env, or in a file (mode 0600) named by %s.client_secret_file", path, line, key, key, key)
	}
	f := fileConfig{Config: *cfg}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		err = yamlError(path, err)
		// A typo elsewhere must not hide the move of the plugins key.
		if m := movedPlugins(data, &f.Plugins); m != nil {
			dir := f.PluginsDir
			if dir == "" {
				dir = "<plugins_dir>"
			}
			err = errors.Join(err, pluginsMovedError(path, m, dir))
		}
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: multiple YAML documents are not supported", path)
	}
	*cfg = f.Config
	if cfg.Sources == nil {
		cfg.Sources = map[string]Source{}
	}
	return movedPlugins(data, &f.Plugins), nil
}

// movedPlugins describes the plugins key n of the instance file data, or
// returns nil when there is none.
func movedPlugins(data []byte, n *yaml.Node) *movedKey {
	if n.Kind == 0 {
		return nil
	}
	m := &movedKey{line: n.Line}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err == nil && len(root.Content) == 1 && root.Content[0].Kind == yaml.MappingNode {
		top := root.Content[0].Content
		for i := 0; i+1 < len(top); i += 2 {
			if top[i].Value == "plugins" {
				m.line = top[i].Line
			}
		}
	}
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			// Only valid kind names are echoed, never another value.
			if k := n.Content[i].Value; pluginKindRE.MatchString(k) {
				m.kinds = append(m.kinds, k)
			}
		}
	}
	return m
}

// yamlError names the file and line of a decoding error, and reports
// unknown keys without Go type names.
func yamlError(path string, err error) error {
	var te *yaml.TypeError
	if errors.As(err, &te) {
		errs := make([]error, 0, len(te.Errors))
		for _, m := range te.Errors {
			if g := unknownRE.FindStringSubmatch(m); g != nil {
				m = fmt.Sprintf("%s: unknown key %q", g[1], g[2])
			}
			errs = append(errs, fmt.Errorf("%s: %s", path, m))
		}
		return errors.Join(errs...)
	}
	return fmt.Errorf("%s: %w", path, err)
}

// pluginsMovedError refuses the plugins.<kind> keys of #145: they moved to
// <plugins_dir>/<kind>/grants.yaml (ADR 0025).
func pluginsMovedError(path string, m *movedKey, dir string) error {
	where := make([]string, 0, len(m.kinds))
	for _, k := range m.kinds {
		where = append(where, filepath.Join(dir, k, GrantsFile))
	}
	if len(where) == 0 {
		where = []string{filepath.Join(dir, "<kind>", GrantsFile)}
	}
	return fmt.Errorf("%s: line %d: plugins: moved to the plugin's folder: write allowed_hosts and credentials in %s (see docs/configuration.md, ADR 0025)",
		path, m.line, strings.Join(where, ", "))
}

func dedupe(in []string) []string {
	seen := make(map[string]bool, len(in))
	var out []string
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func environMap(environ []string) map[string]string {
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func applyEnv(cfg *Config, env map[string]string) error {
	str := func(name string, dst *string) {
		if v, ok := env[envPrefix+name]; ok {
			*dst = v
		}
	}
	str("INSTANCE_NAME", &cfg.Instance.Name)
	str("LISTEN", &cfg.Listen)
	str("METRICS_LISTEN", &cfg.Metrics.Listen)
	str("DATABASE_DSN", &cfg.Database.DSN)
	str("SECRETS_KEY_FILE", &cfg.Secrets.KeyFile)
	if v, ok := env[KeyEnv]; ok && v != "" {
		cfg.Secrets.Key = newSecret(v)
	}
	if v, ok := env[envPrefix+"SECRETS_PREVIOUS_KEY_FILES"]; ok {
		cfg.Secrets.PreviousKeyFiles = nil
		for _, f := range strings.Split(v, ",") {
			if f = strings.TrimSpace(f); f != "" {
				cfg.Secrets.PreviousKeyFiles = append(cfg.Secrets.PreviousKeyFiles, f)
			}
		}
	}
	str("LOG_LEVEL", &cfg.Log.Level)
	str("LOG_FORMAT", &cfg.Log.Format)
	str("HTTP_USER_AGENT", &cfg.HTTP.UserAgent)
	str("PLUGINS_DIR", &cfg.PluginsDir)
	str("API_BOOTSTRAP_TOKEN_FILE", &cfg.API.BootstrapTokenFile)
	list := func(name string, dst *[]string) {
		if v, ok := env[envPrefix+name]; ok {
			*dst = nil
			for _, r := range strings.Split(v, ",") {
				if r = strings.TrimSpace(r); r != "" {
					*dst = append(*dst, r)
				}
			}
		}
	}
	list("ROLES", &cfg.Roles)
	list("HTTP_ALLOW_NETWORKS", &cfg.HTTP.AllowNetworks)
	list("HTTP_ALLOW_HTTP_HOSTS", &cfg.HTTP.AllowHTTPHosts)
	list("HTTP_ALLOW_PRIVATE_HOSTS", &cfg.HTTP.AllowPrivateHosts)
	list("HTTP_TRUSTED_PROXIES", &cfg.HTTP.TrustedProxies)
	if v, ok := env[envPrefix+"HTTP_CA_FILE"]; ok {
		cfg.HTTP.CAFile = v
	}

	// ANGELIA_SOURCES_<KIND>_BASE_URL and _TOKEN_ENV; "-" in a kind is "_".
	keys := make([]string, 0)
	for k := range env {
		if strings.HasPrefix(k, envPrefix+"SOURCES_") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		rest := strings.TrimPrefix(k, envPrefix+"SOURCES_")
		var field string
		switch {
		case strings.HasSuffix(rest, "_BASE_URL"):
			field = "base_url"
			rest = strings.TrimSuffix(rest, "_BASE_URL")
		case strings.HasSuffix(rest, "_TOKEN_ENV"):
			field = "token_env"
			rest = strings.TrimSuffix(rest, "_TOKEN_ENV")
		default:
			continue // reserved prefix, but not a config key
		}
		if rest == "" {
			return fmt.Errorf("environment variable %s: missing source kind", k)
		}
		kind := strings.ToLower(strings.ReplaceAll(rest, "_", "-"))
		s := cfg.Sources[kind]
		if field == "base_url" {
			s.BaseURL = env[k]
		} else {
			s.TokenEnv = env[k]
		}
		cfg.Sources[kind] = s
	}
	return nil
}

// Validate checks every value and reports all problems at once.
func (c *Config) Validate() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if !instanceRE.MatchString(c.Instance.Name) {
		bad("instance.name %q: must match ^[a-z0-9][a-z0-9.-]{0,62}$ (lower-case letters, digits, '.' and '-', 1-63 characters, starting with a letter or digit)", c.Instance.Name)
	}

	listenHost, listenPort := checkListen("listen", c.Listen, bad)
	if c.Metrics.Listen != "" {
		host, port := checkListen("metrics.listen", c.Metrics.Listen, bad)
		if port != 0 && port == listenPort && sameHost(host, listenHost) {
			bad("metrics.listen %q: must differ from listen %q", c.Metrics.Listen, c.Listen)
		}
	}

	if u, err := url.Parse(c.Database.DSN); err != nil || u.Scheme == "" {
		bad("database.dsn: must be a URL such as sqlite:///path or postgres://host/db")
	} else {
		switch strings.ToLower(u.Scheme) {
		case "sqlite":
			if u.Path == "" {
				bad("database.dsn: sqlite DSN needs a file path, e.g. sqlite:///var/lib/angelia/angelia.db")
			}
		case "postgres", "postgresql":
			if u.Host == "" {
				bad("database.dsn: postgres DSN needs a host")
			}
		default:
			bad("database.dsn: unsupported scheme %q (want sqlite or postgres)", u.Scheme)
		}
	}

	if len(c.Roles) == 0 {
		bad("roles: must not be empty")
	}
	if len(c.Roles) > 1 && slices.Contains(c.Roles, "all") {
		bad("roles: \"all\" cannot be combined with other roles")
	}
	for _, r := range c.Roles {
		if !validRoles[r] {
			bad("roles: unknown role %q (want api, scheduler, worker, dispatcher or all)", r)
		}
	}

	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		bad("log.level %q: want debug, info, warn or error", c.Log.Level)
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		bad("log.format %q: want json or text", c.Log.Format)
	}

	if strings.TrimSpace(c.HTTP.UserAgent) == "" || strings.ContainsAny(c.HTTP.UserAgent, "\r\n") {
		bad("http.user_agent: must be non-empty and on one line")
	}
	for i, n := range c.HTTP.AllowNetworks {
		if p, err := netip.ParsePrefix(n); err != nil {
			bad("http.allow_networks[%d] %q: must be a CIDR prefix such as 10.0.0.0/8 or fd00::/8", i, n)
		} else if p.Addr().Is4In6() {
			// The guard checks IPv4-mapped addresses as IPv4, so such a
			// prefix would never match.
			bad("http.allow_networks[%d] %q: write an IPv4-mapped prefix in IPv4 form, such as 10.0.0.0/8", i, n)
		}
	}
	for i, h := range c.HTTP.AllowHTTPHosts {
		if !hostRE.MatchString(h) {
			bad("http.allow_http_hosts[%d] %q: must be a lower-case host name or IPv4 address, without scheme or port", i, h)
		}
	}
	if n := len(c.HTTP.AllowPrivateHosts); n > MaxAllowPrivateHosts {
		bad("http.allow_private_hosts: at most %d entries, got %d", MaxAllowPrivateHosts, n)
	}
	seenPrivate := make(map[string]bool, len(c.HTTP.AllowPrivateHosts))
	for i, h := range c.HTTP.AllowPrivateHosts {
		switch _, err := netip.ParseAddr(h); {
		case len(h) > maxHostNameLen:
			bad("http.allow_private_hosts[%d] %q: longer than %d characters", i, h, maxHostNameLen)
		case strings.IndexFunc(h, func(r rune) bool { return r >= utf8.RuneSelf }) >= 0:
			bad("http.allow_private_hosts[%d] %q: must be ASCII; write an internationalised name in its xn-- form", i, h)
		case err == nil || netguard.NonCanonicalIP(h):
			bad("http.allow_private_hosts[%d] %q: an IP address; use http.allow_networks for addresses", i, h)
		case !hostRE.MatchString(h):
			bad("http.allow_private_hosts[%d] %q: must be a lower-case host name, without wildcard, scheme, port or trailing dot", i, h)
		case seenPrivate[h]:
			bad("http.allow_private_hosts[%d] %q: listed twice", i, h)
		}
		seenPrivate[h] = true
	}

	for i, n := range c.HTTP.TrustedProxies {
		if _, err := parseTrustedProxy(n); err != nil {
			bad("http.trusted_proxies[%d] %q: %w", i, n, err)
		}
	}
	if strings.ContainsAny(c.HTTP.CAFile, "\r\n") {
		bad("http.ca_file: must be a single-line path")
	}
	errs = append(errs, c.HTTP.HostLimits.validate()...)
	errs = append(errs, c.Exec.validate()...)

	kinds := make([]string, 0, len(c.Sources))
	for k := range c.Sources {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		s := c.Sources[k]
		if len(k) > maxKindLen || !kindRE.MatchString(k) {
			bad("sources: invalid source name (want 1 to %d lower-case letters, digits and single hyphens)", maxKindLen)
			continue
		}
		if s.Kind != "" && (len(s.Kind) > maxKindLen || !kindRE.MatchString(s.Kind)) {
			bad("sources.%s.kind: invalid kind (want 1 to %d lower-case letters, digits and single hyphens)", k, maxKindLen)
		}
		if kind := kindOf(k, s); slices.Contains(urlKinds, kind) {
			// The URL is each watch's url coordinate; credentials for
			// watch-chosen URLs are a follow-up (ADR 0038, #97 D57).
			switch {
			case k != kind:
				bad("sources.%s.kind: %s takes its URL from each watch and has no named instances; use source: %s in the watch", k, kind, kind)
			case s != (Source{}):
				bad("sources.%s: this kind takes no key (no base_url, token_env, auth or api): the URL is each watch's url coordinate and no credential is sent", k)
			}
			continue
		}
		if s.BaseURL != "" {
			u, err := url.Parse(s.BaseURL)
			switch {
			case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
				bad("sources.%s.base_url: must be an absolute http(s) URL", k)
			case u.User != nil:
				bad("sources.%s.base_url: credentials not allowed in base_url; use token_env or auth", k)
			case kindOf(k, s) == ociKind && (strings.EqualFold(u.Hostname(), "docker.io") || strings.EqualFold(u.Hostname(), "index.docker.io")):
				bad("sources.%s.base_url: %s is not a registry endpoint; Docker Hub's registry is https://registry-1.docker.io (or leave base_url unset)", k, u.Hostname())
			case kindOf(k, s) == ociKind && (strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != ""):
				bad("sources.%s.base_url: an oci registry is a bare origin (scheme and host, no path, query or fragment)", k)
			}
		}
		switch {
		case s.API == "":
		case kindOf(k, s) != pypiKind:
			bad("sources.%s.api: only pypi sources take api (this source is of kind %s)", k, kindOf(k, s))
		case s.API != SourceAPIJSON && s.API != SourceAPISimple:
			bad("sources.%s.api: must be %s or %s", k, SourceAPIJSON, SourceAPISimple)
		}
		if s.TokenEnv != "" {
			switch {
			case hasTokenPrefix(s.TokenEnv):
				bad("sources.%s.token_env: looks like a token, not an environment variable name", k)
			case !envNameRE.MatchString(s.TokenEnv):
				bad("sources.%s.token_env: must be an environment variable name, not a token", k)
			case ReservedEnvName(s.TokenEnv):
				bad("sources.%s.token_env: names starting with %s are always refused: they hold the instance's own settings, such as %s", k, envPrefix, KeyEnv)
			}
		}
		validateAuth(k, s, bad)
		if kindOf(k, s) == ociKind {
			validateOCICredential(k, s, bad)
		}
		if (s.TokenEnv != "" || !s.Auth.IsZero()) && s.BaseURL != "" {
			// A credential over plain http needs the host in
			// http.allow_http_hosts, like a webhook (decision D12).
			if u, err := url.Parse(s.BaseURL); err == nil && u.Scheme == "http" && !slices.Contains(c.HTTP.AllowHTTPHosts, strings.ToLower(u.Hostname())) {
				bad("sources.%s.base_url: a source with a credential (token_env or auth) may use http:// only for a host listed in http.allow_http_hosts; use https:// or list %s", k, strings.ToLower(u.Hostname()))
			}
		}
	}
	switch {
	case c.Secrets.KeyFile != "" && !c.Secrets.Key.IsZero():
		bad("secrets: both secrets.key_file and %s are set; set one", KeyEnv)
	case len(c.Secrets.PreviousKeyFiles) > 0 && c.Secrets.KeyFile == "" && c.Secrets.Key.IsZero():
		bad("secrets.previous_key_files: set secrets.key_file (or %s) too: previous keys only decrypt", KeyEnv)
	}
	for i, f := range c.Secrets.PreviousKeyFiles {
		if f == "" {
			bad("secrets.previous_key_files[%d]: must not be empty", i)
		}
	}
	if !filepath.IsAbs(c.PluginsDir) {
		bad("plugins_dir %q: must be an absolute path", c.PluginsDir)
	}
	for i, n := range c.API.AllowedEnv {
		switch {
		case !envNameRE.MatchString(n):
			bad("api.allowed_env[%d]: must be an environment variable name", i)
		case ReservedEnvName(n):
			bad("api.allowed_env[%d]: names starting with %s are always refused", i, envPrefix)
		}
	}
	switch f := c.API.BootstrapTokenFile; {
	case LooksLikeToken(f):
		// Never echoed: the value is a credential put in the wrong place.
		bad("api.bootstrap_token_file: holds a token, not a path; write the token into a file (mode 0600) and name the file here")
	case strings.ContainsAny(f, "\r\n"):
		bad("api.bootstrap_token_file: must be a single-line path")
	}
	if c.API.MaxWatches < 0 {
		bad("api.max_watches: must be 0 (no cap) or more")
	}
	c.UI.validate(bad)
	c.History.validate(bad)
	return errors.Join(errs...)
}

// checkListen reports a listen address that is not host:port with a port
// from 1 to 65535. The returned port is 0 for such an address.
func checkListen(key, addr string, bad func(string, ...any)) (string, int) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		bad("%s %q: must be host:port", key, addr)
		return "", 0
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		bad("%s %q: invalid port", key, addr)
		return "", 0
	}
	return host, p
}

// sameHost reports whether two listen hosts, on one port, name the same
// address. An empty or unspecified host covers every address. Names are not
// resolved: two spellings that only DNS joins fail when serve binds.
func sameHost(a, b string) bool {
	ipA, errA := netip.ParseAddr(a)
	ipB, errB := netip.ParseAddr(b)
	switch {
	case a == "" || b == "" || (errA == nil && ipA.IsUnspecified()) || (errB == nil && ipB.IsUnspecified()):
		return true
	case errA == nil && errB == nil:
		return ipA == ipB
	}
	return strings.EqualFold(a, b)
}

// validateAuth checks sources.<k>.auth. Only references are accepted, so a
// value is never echoed: a token pasted into a *_ref key is not a valid
// secret name (names are lower-case), and a username that looks like a
// token is refused without being printed.
// kindOf is the kind of the source configured as sources.<name>: s.Kind, else
// the name.
func kindOf(name string, s Source) string {
	if s.Kind != "" {
		return s.Kind
	}
	return name
}

func validateAuth(k string, s Source, bad func(string, ...any)) {
	a := s.Auth
	if a.IsZero() {
		return
	}
	switch a.EffectiveType() {
	case AuthBearer, AuthNPMAuthToken:
		if a.Username != "" || a.PasswordRef != "" {
			bad("sources.%s.auth: type %s takes token_ref only, not username or password_ref", k, a.EffectiveType())
		}
		if a.TokenRef == "" {
			bad("sources.%s.auth.token_ref: required for type %s", k, a.EffectiveType())
		}
	case AuthBasic:
		if kind := kindOf(k, s); kind == "github-tag" || kind == "gitlab-release" {
			bad("sources.%s.auth.type: basic is not accepted by this registry; use bearer", k)
		}
		if a.TokenRef != "" {
			bad("sources.%s.auth: type basic takes username and password_ref, not token_ref", k)
		}
		if a.Username == "" || strings.ContainsAny(a.Username, ":\r\n") {
			bad("sources.%s.auth.username: required for type basic, without ':' or line breaks", k)
		} else if hasTokenPrefix(a.Username) {
			bad("sources.%s.auth.username: looks like a token, not a user name", k)
		}
		if a.PasswordRef == "" {
			bad("sources.%s.auth.password_ref: required for type basic", k)
		}
	default:
		bad("sources.%s.auth.type: want bearer, basic or npm_auth_token", k)
	}
	for _, r := range []struct{ key, v string }{{"token_ref", a.TokenRef}, {"password_ref", a.PasswordRef}} {
		if r.v != "" && !secrets.ValidName(r.v) {
			bad("sources.%s.auth.%s: must be the name of a stored secret (^[a-z0-9][a-z0-9._-]{0,62}$), not a value", k, r.key)
		}
	}
	if s.TokenEnv != "" {
		bad("sources.%s: set token_env or auth, not both", k)
	}
}

// validateOCICredential checks the credential rules of an oci source (D44
// of ADR 0037): the credential is a username and a stored password sent to
// the token realm or to a registry that asks for Basic, and only a source
// pinned to its registry by base_url carries one (D41), because the built-in
// oci contacts whatever registry each watch names.
func validateOCICredential(k string, s Source, bad func(string, ...any)) {
	if s.TokenEnv != "" {
		bad("sources.%s.token_env: not accepted for an oci source; use auth with type basic (username and password_ref)", k)
	}
	if s.Auth.IsZero() {
		return
	}
	// An unknown type is reported by validateAuth already.
	if t := s.Auth.EffectiveType(); t == AuthBearer || t == AuthNPMAuthToken {
		bad("sources.%s.auth.type: an oci source accepts basic only (username and password_ref; the password may be an access token), not %s", k, t)
	}
	if s.BaseURL == "" {
		bad("sources.%s.auth: an oci source sends a credential only when pinned to one registry; set sources.%s.base_url to the registry's origin", k, k)
	}
}

// IsEnvName reports whether s is a valid environment variable name. Other
// files that reference a secret by variable name (the watch file) use it so
// the rule is the same everywhere.
func IsEnvName(s string) bool { return envNameRE.MatchString(s) }

// ReservedEnvName reports whether s starts with ANGELIA_. Those variables
// hold the instance's own settings, the secrets key among them, so no
// *_env or token_env reference may name one: not in the instance config,
// a grants.yaml, the watch file or the API.
func ReservedEnvName(s string) bool { return strings.HasPrefix(s, envPrefix) }

// ReservedEnvRefusal starts the error of a reference to an ANGELIA_ name.
const ReservedEnvRefusal = "names starting with " + envPrefix + " are always refused"

// LooksLikeToken reports whether v starts with a well-known credential prefix
// or holds an Angelia API token anywhere ([format.Contains], the full pattern
// of ADR 0030 T1). A bare "ang_" prefix is deliberately not in tokenStart: it
// would refuse ordinary names such as "ang_team" (ADR 0030 T9). Callers must
// not echo v when it does.
func LooksLikeToken(v string) bool { return hasTokenPrefix(v) || format.Contains(v) }

func hasTokenPrefix(v string) bool {
	for _, p := range tokenStart {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	return false
}

// resolveTokens runs after Validate, so every token_env here is a plain
// variable name that is safe to print. An empty variable counts as unset.
func (c *Config) resolveTokens(env map[string]string) {
	c.Tokens = map[string]secret{}
	c.warnings = nil
	for i, n := range c.HTTP.AllowNetworks {
		if p, err := netip.ParsePrefix(n); err == nil && p.Bits() == 0 {
			c.warnings = append(c.warnings, fmt.Sprintf("http.allow_networks[%d] %s allows every address: the SSRF guard is off for this address family", i, n))
		}
	}
	for i, p := range c.HTTP.TrustedProxyPrefixes() {
		if p.Bits() == 0 {
			c.warnings = append(c.warnings, fmt.Sprintf("http.trusted_proxies[%d] %s trusts every address: any client can choose the address it is counted under", i, p))
		}
	}
	kinds := make([]string, 0, len(c.Sources))
	for k := range c.Sources {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if s := c.Sources[k]; (s.TokenEnv != "" || !s.Auth.IsZero()) && !SendsCredential(c.SourceKind(k)) {
			c.warnings = append(c.warnings, fmt.Sprintf("sources.%s: no built-in source of this kind sends a credential (kinds: %s); the key is ignored", k, strings.Join(credentialKinds, ", ")))
		}
		name := c.Sources[k].TokenEnv
		if name == "" {
			continue
		}
		if env[name] == "" {
			c.warnings = append(c.warnings, fmt.Sprintf("sources.%s.token_env: environment variable %s is not set or empty", k, name))
			continue
		}
		c.Tokens[k] = newSecret(env[name])
	}
	c.warnings = append(c.warnings, c.Exec.execWarnings(env)...)
}

// Warnings lists non-fatal findings, such as a token_env naming an unset variable.
func (c *Config) Warnings() []string { return slices.Clone(c.warnings) }

// SourceKind returns the kind of the source configured under name: its kind
// key when it is a named instance, otherwise name itself.
func (c *Config) SourceKind(name string) string {
	return kindOf(name, c.Sources[name])
}

// SourceToken returns the token for a source (its name; a built-in's is its kind), read from the environment
// variable named by its token_env. It is empty when none is configured or set.
func (c *Config) SourceToken(name string) string { return reveal(c.Tokens[name]) }
