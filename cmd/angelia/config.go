package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/secrets"
	"github.com/angelia-dev/angelia/internal/store/open"
	"github.com/angelia-dev/angelia/internal/watchfile"
)

func newConfigCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect the instance configuration",
	}
	cmd.AddCommand(newConfigCheckCmd())
	return cmd
}

// historyLine is the config check summary of history.retention.
func historyLine(r config.Retention) string {
	if r.Off() {
		return "history: events and deliveries kept forever (history.retention: off)"
	}
	d := r.Duration.String()
	if r.Duration%(24*time.Hour) == 0 {
		d = fmt.Sprintf("%d days", r.Duration/(24*time.Hour))
	}
	return "history: events and deliveries pruned after " + d + " (history.retention)"
}

func newConfigCheckCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Validate the instance configuration and exit non-zero if invalid",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := cmd.Flags().GetString("config")
			if err != nil {
				return err
			}
			if path == "" {
				path = os.Getenv("ANGELIA_CONFIG")
			}
			cfg, err := config.Load(cmd.Context(), config.Options{Path: path, Environ: os.Environ()})
			if err != nil {
				return fmt.Errorf("invalid configuration: %w", err)
			}
			for _, w := range cfg.Warnings() {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			if _, err := cfg.HTTP.LoadCAPool(); err != nil {
				return fmt.Errorf("invalid configuration: %w", err)
			}
			if err := checkExecCommands(cfg); err != nil {
				return fmt.Errorf("invalid configuration: %w", err)
			}
			if err := checkUISecretFiles(cfg, cmd.ErrOrStderr()); err != nil {
				return err
			}
			secretsLine, err := checkSecretsConfig(cmd.Context(), cfg, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if err := checkSourceSecretsOnDisk(cmd.Context(), cfg, cmd.ErrOrStderr()); err != nil {
				return err
			}
			plugins, warns, err := config.LoadPlugins(cmd.Context(), cfg.PluginsDir, os.Environ())
			for _, w := range warns {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			unreadable := false
			if errors.Is(err, config.ErrPluginsDirUnreadable) && cfg.PluginsDirIsDefault() {
				// The default folder may belong to the service user; only a
				// configured plugins_dir must be readable (#184).
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v; plugins not checked\n", err)
				err, unreadable = nil, true
			}
			if err != nil {
				return fmt.Errorf("invalid plugins: %w", err)
			}
			if err := checkInstancePluginClash(cfg, plugins); err != nil {
				return err
			}
			kindWarns, err := pluginKindWarnings(cfg, plugins)
			if err != nil {
				return err
			}
			kindWarns = append(kindWarns, sourceKeyWarnings(cfg, plugins)...)
			kindWarns = append(kindWarns, storedTargetWarnings(cmd.Context(), cfg, plugins)...)
			kindWarns = append(kindWarns, hostLimitWarnings(cfg, plugins)...)
			for _, w := range kindWarns {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			show := func(w io.Writer) error {
				if err := printHostLimits(w, cfg); err != nil {
					return err
				}
				if unreadable {
					if _, err := fmt.Fprintf(w, "plugins in %s: not readable, not checked\n", cfg.PluginsDir); err != nil {
						return err
					}
				} else if err := printPlugins(w, cfg.PluginsDir, plugins); err != nil {
					return err
				}
				_, err := fmt.Fprintf(w, "%s\n%s\n", secretsLine, historyLine(cfg.History.Retention))
				return err
			}
			watches, err := watchesPath(cmd)
			if err != nil {
				return err
			}
			if watches == "" {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), "configuration OK"); err != nil {
					return err
				}
				return show(cmd.OutOrStdout())
			}
			f, err := parseWatchFile(cfg, watches)
			if err != nil {
				return err
			}
			for _, w := range f.Warnings {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			for _, w := range shoutrrrWarnings(cmd.Context(), cfg, f.Sinks, os.LookupEnv) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			for _, w := range mqttWarnings(cfg, f.Sinks) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "configuration OK; watch file OK: %d sinks, %d watches, %d subscriptions\n", len(f.Sinks), len(f.Watches), len(f.Subscriptions)); err != nil {
				return err
			}
			return show(cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("watches", "", watchesFlagHelp)
	return cmd
}

// pluginKindWarnings warns about a plugin whose kind is a built-in source or
// sink kind: the built-in is the one used.
func pluginKindWarnings(cfg *config.Config, plugins []config.InstalledPlugin) ([]string, error) {
	reg, err := watchSources(cfg)
	if err != nil {
		return nil, err
	}
	builtin := slices.Concat(reg.Kinds(), watchfile.SinkKinds, execSinkKinds(cfg))
	var warns []string
	for _, p := range plugins {
		if slices.Contains(builtin, p.Kind) {
			warns = append(warns, fmt.Sprintf("plugin kind %s is a built-in kind; the built-in is used", printable(p.Kind)))
		}
	}
	return warns, nil
}

// printPlugins shows, for each installed plugin, the hosts it may reach and
// the hosts that get a credential, with the header and scheme (#184 Q4).
// It names the variable that holds a token, never the token.
func printPlugins(w io.Writer, dir string, plugins []config.InstalledPlugin) error {
	var b strings.Builder
	if len(plugins) == 0 {
		fmt.Fprintf(&b, "plugins in %s: none\n", dir)
	} else {
		fmt.Fprintf(&b, "plugins in %s: %d\n", dir, len(plugins))
	}
	for _, p := range plugins {
		fmt.Fprintf(&b, "  %s\n", p.Kind)
		var hosts []string
		from := map[string][]string{}
		add := func(h, origin string) {
			if _, seen := from[h]; !seen {
				hosts = append(hosts, h)
			}
			from[h] = append(from[h], origin)
		}
		for _, h := range p.ManifestHosts {
			add(printable(strings.TrimSuffix(strings.ToLower(h), ".")), "manifest")
		}
		for _, h := range p.Grants.AllowedHosts {
			add(h, "grants")
		}
		if len(hosts) == 0 {
			b.WriteString("    allowed hosts: none\n")
		} else {
			parts := make([]string, len(hosts))
			for i, h := range hosts {
				parts[i] = fmt.Sprintf("%s (%s)", h, strings.Join(from[h], ", "))
			}
			fmt.Fprintf(&b, "    allowed hosts: %s\n", strings.Join(parts, ", "))
		}
		keys := make([]string, 0, len(p.Grants.Credentials))
		for k := range p.Grants.Credentials {
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			b.WriteString("    credentials: none\n")
			continue
		}
		slices.Sort(keys)
		b.WriteString("    credentials:\n")
		for _, k := range keys {
			c := p.Grants.Credentials[k]
			hostPort := k
			if _, _, err := net.SplitHostPort(k); err != nil {
				hostPort = net.JoinHostPort(k, "443")
			}
			header := c.Header
			if header == "" {
				header = "Authorization"
			}
			scheme := ""
			if c.Scheme != "" {
				scheme = c.Scheme + " "
			}
			unset := ""
			if p.Token(k) == "" {
				unset = ", not set"
			}
			fmt.Fprintf(&b, "      %s  %s: %s<token from $%s%s>\n", hostPort, header, scheme, c.TokenEnv, unset)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// printable quotes a manifest value that is not plain printable ASCII, so
// that a plugin's manifest cannot write control characters to a terminal.
func printable(s string) string {
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return strconv.Quote(s)
		}
	}
	return s
}

// checkSecretsConfig reads the secrets keys, as serve does (a bad or loose
// key file fails the check), and counts the stored secrets read-only,
// without creating or migrating the database. It returns the summary line
// ("secrets: no key configured (0 stored)") and fails, like serve would,
// when stored secrets have no configured key.
func checkSecretsConfig(ctx context.Context, cfg *config.Config, warn io.Writer) (string, error) {
	keys, warns, err := secrets.LoadKeyring(cfg.Secrets.KeyConfig())
	if err != nil {
		return "", fmt.Errorf("invalid secrets key: %w", err)
	}
	for _, w := range warns {
		_, _ = fmt.Fprintln(warn, "warning:", w)
	}
	counts := map[string]int64{}
	bctx, cancel := helperContext(ctx)
	c, err := open.SecretKeyCounts(bctx, cfg.Database.DSN)
	cancel()
	switch {
	case errors.Is(err, open.ErrNoDatabase):
	case err != nil:
		// Not counted: say so, instead of a summary that claims 0 stored.
		_, _ = fmt.Fprintf(warn, "warning: secrets: stored secrets not checked: %v\n", err)
		return keysLine(keys) + "; stored secrets not checked", nil
	default:
		counts = c
	}
	if err := secrets.CheckCounts(counts, keys); err != nil {
		return "", err
	}
	return secrets.Summary(counts, keys), nil
}

// keysLine names the configured keys, for a store whose secrets are not
// counted.
func keysLine(keys *secrets.Keyring) string {
	if keys == nil {
		return "secrets: no key configured"
	}
	s := "secrets: key " + keys.PrimaryID()
	if prev := len(keys.IDs()) - 1; prev > 0 {
		s += fmt.Sprintf(" and %d previous key%s", prev, plural(prev))
	}
	return s
}

// helperTimeoutDefault bounds each read-only store helper of `config check`
// and of the start-up secrets check: a database that accepts the connection
// and never answers must not hang them. The DSN's own connect_timeout (or
// PGCONNECT_TIMEOUT) bounds the connect on its own.
const helperTimeoutDefault = 10 * time.Second

// helperTimeout is a variable so that a test can shorten it.
var helperTimeout = helperTimeoutDefault

// helperContext returns ctx bounded by helperTimeout.
func helperContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, helperTimeout)
}

// checkSourceSecretsOnDisk checks the stored secrets named by
// sources.<kind>.auth against the database, read-only and by metadata (name
// and hosts) as serve does at start. With no database yet there is
// nothing to check against, which is a warning when a source names one.
func checkSourceSecretsOnDisk(ctx context.Context, cfg *config.Config, warn io.Writer) error {
	if len(sourceRefs(cfg)) == 0 {
		return nil
	}
	bctx, cancel := helperContext(ctx)
	defer cancel()
	hosts, err := open.SecretHosts(bctx, cfg.Database.DSN)
	switch {
	case errors.Is(err, open.ErrNoDatabase):
		_, _ = fmt.Fprintln(warn, "warning: source credentials not checked: the database does not exist yet; store the secrets named by sources.<kind>.auth before serve")
		return nil
	case err != nil:
		_, _ = fmt.Fprintf(warn, "warning: source credentials not checked: %v\n", err)
		return nil
	}
	if err := checkSourceSecrets(cfg, hosts); err != nil {
		return fmt.Errorf("source credentials: %w", err)
	}
	return nil
}

// storedTargetWarnings reads the sources of the stored targets read-only,
// like the secrets check, and warns about those that are no longer
// configured or changed kind. A database that is missing or unreadable is
// not an error here.
func storedTargetWarnings(ctx context.Context, cfg *config.Config, plugins []config.InstalledPlugin) []string {
	bctx, cancel := helperContext(ctx)
	defer cancel()
	stored, err := open.StoredTargetSources(bctx, cfg.Database.DSN)
	if err != nil {
		if !errors.Is(err, open.ErrNoDatabase) {
			return []string{fmt.Sprintf("stored targets not checked against the sources: %v", err)}
		}
		return nil
	}
	reg, err := watchSources(cfg)
	if err != nil {
		return nil
	}
	kinds := make([]string, len(plugins))
	for i, p := range plugins {
		kinds[i] = p.Kind
	}
	return storedSourceWarnings(reg, stored, kinds)
}

// checkUISecretFiles reads the client secret files of the UI's identity
// providers. The env variants were checked by Load (a warning).
func checkUISecretFiles(cfg *config.Config, stderr io.Writer) error {
	if !cfg.UI.Enabled {
		return nil
	}
	type reader func() (secrets.Value, string, error)
	var files []reader
	if cfg.UI.GitHub.ClientSecretFile != "" {
		files = append(files, cfg.UI.GitHub.ClientSecret)
	}
	for _, o := range cfg.UI.OIDC {
		if o.ClientSecretFile != "" {
			files = append(files, o.ClientSecret)
		}
	}
	for _, read := range files {
		_, w, err := read()
		if err != nil {
			return fmt.Errorf("invalid configuration: %w", err)
		}
		if w != "" {
			_, _ = fmt.Fprintln(stderr, "warning:", w)
		}
	}
	return nil
}
