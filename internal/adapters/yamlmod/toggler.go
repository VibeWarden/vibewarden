// Package yamlmod provides a ports.FeatureToggler implementation that
// modifies vibewarden.yaml using gopkg.in/yaml.v3 node trees so that YAML
// comments and existing structure are preserved on write.
package yamlmod

import (
	"context"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/vibewarden/vibewarden/internal/domain/scaffold"
)

// permConfig is the permission mode used when the upserter has to create
// vibewarden.yaml from scratch. Owner-read/write only, so a file that only
// vibew has ever touched starts closed.
//
// It is a fallback, not a policy: an existing file keeps whatever mode it has
// (see atomicfile.WriteAtomic). Forcing 0600 on every write used to downgrade
// the 0644 `vibew init` writes, which left the config unreadable to the
// non-root sidecar — see ADR-117 §7.
const permConfig = os.FileMode(0o600)

// Toggler implements ports.FeatureToggler by reading and writing
// vibewarden.yaml via yaml.v3 node trees.
type Toggler struct{}

// NewToggler creates a new Toggler.
func NewToggler() *Toggler { return &Toggler{} }

// ReadFeatures parses the vibewarden.yaml at path and returns the current
// feature state.
func (t *Toggler) ReadFeatures(_ context.Context, path string) (*scaffold.FeatureState, error) {
	root, err := readNode(path)
	if err != nil {
		return nil, err
	}

	state := &scaffold.FeatureState{}

	// upstream.port
	state.UpstreamPort = intField(root, "upstream", "port")

	// tls.enabled
	state.TLSEnabled = boolField(root, "tls", "enabled")

	// auth section presence (kratos key present + auth key present)
	state.AuthEnabled = hasKey(root, "auth") || hasKey(root, "kratos")

	// rate_limit.enabled
	state.RateLimitEnabled = boolField(root, "rate_limit", "enabled")

	// admin.enabled
	state.AdminEnabled = boolField(root, "admin", "enabled")

	// metrics.enabled
	state.MetricsEnabled = boolField(root, "metrics", "enabled")

	// waf.enabled
	state.WAFEnabled = boolField(root, "waf", "enabled")

	return state, nil
}

// EnableFeature enables the named feature in the file at path. The file is
// written back atomically (temp file + rename). Returns
// scaffold.ErrFeatureAlreadyEnabled when the feature is already on. The
// returned Diff lists the fields this call added or changed so that the CLI
// can render a precise summary.
func (t *Toggler) EnableFeature(_ context.Context, path string, feature scaffold.Feature, opts scaffold.FeatureOptions) (scaffold.Diff, error) {
	doc, src, err := readDoc(path)
	if err != nil {
		return scaffold.Diff{}, err
	}
	root := doc.Content[0]

	builder := NewDiffBuilder()

	switch feature {
	case scaffold.FeatureAuth:
		if hasKey(root, "auth") || hasKey(root, "kratos") {
			return scaffold.Diff{}, fmt.Errorf("add auth: %w", scaffold.ErrFeatureAlreadyEnabled)
		}
		appendAuthBlock(root, builder)

	case scaffold.FeatureRateLimit:
		if boolField(root, "rate_limit", "enabled") {
			return scaffold.Diff{}, fmt.Errorf("add rate-limiting: %w", scaffold.ErrFeatureAlreadyEnabled)
		}
		appendRateLimitBlock(root, builder)

	case scaffold.FeatureTLS:
		if boolField(root, "tls", "enabled") {
			// When TLS is already enabled, allow updating domain/provider
			// when the caller provides a domain. This makes
			// `vibew add tls --domain newdomain.com` idempotent and useful.
			if opts.TLSDomain != "" {
				provider := opts.TLSProvider
				if provider == "" {
					provider = "letsencrypt"
				}
				upsertTLSBlock(root, builder, opts.TLSDomain, provider)
			} else {
				return scaffold.Diff{}, fmt.Errorf("add tls: %w", scaffold.ErrFeatureAlreadyEnabled)
			}
		} else {
			provider := opts.TLSProvider
			if provider == "" {
				provider = "letsencrypt"
			}
			upsertTLSBlock(root, builder, opts.TLSDomain, provider)
		}

	case scaffold.FeatureAdmin:
		if boolField(root, "admin", "enabled") {
			return scaffold.Diff{}, fmt.Errorf("add admin: %w", scaffold.ErrFeatureAlreadyEnabled)
		}
		upsertAdminBlock(root, builder)

	case scaffold.FeatureMetrics:
		if boolField(root, "metrics", "enabled") {
			return scaffold.Diff{}, fmt.Errorf("add metrics: %w", scaffold.ErrFeatureAlreadyEnabled)
		}
		appendMetricsBlock(root, builder)

	case scaffold.FeatureWAF:
		if boolField(root, "waf", "enabled") {
			return scaffold.Diff{}, fmt.Errorf("add waf: %w", scaffold.ErrFeatureAlreadyEnabled)
		}
		mode := opts.WAFMode
		if mode == "" {
			mode = "detect"
		}
		upsertWAFBlock(root, builder, mode)

	default:
		return scaffold.Diff{}, fmt.Errorf("unknown feature %q", feature)
	}

	preserveBlankLines(src, root)

	if err := writeDoc(path, doc, src); err != nil {
		return scaffold.Diff{}, err
	}
	return builder.Build(path), nil
}

// --------------------------------------------------------------------------
// YAML node helpers
// --------------------------------------------------------------------------

// readDoc reads the YAML file at path and returns its document node together
// with the raw source bytes it was parsed from. The document node is always
// returned with exactly one content child (the root mapping), which is an
// empty mapping when the file was empty.
//
// The document node — not just the root mapping — is returned because yaml.v3
// attaches a trailing commented-out stanza (the "Escape hatches" block written
// by `vibew init`) to the document's FootComment. Rebuilding a fresh document
// around the root mapping drops it.
//
// The source bytes are returned so callers can restore the original blank-line
// layout via preserveBlankLines before writing back.
//
// Returns scaffold.ErrConfigNotFound when the file does not exist.
func readDoc(path string) (*yaml.Node, []byte, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is the vibewarden.yaml config file resolved from project root
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf("%w: %s", scaffold.ErrConfigNotFound, path)
		}
		return nil, nil, fmt.Errorf("reading %s: %w", path, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return &doc, data, nil
	}
	// Wrap an empty mapping node when the file was empty.
	return &yaml.Node{
		Kind:    yaml.DocumentNode,
		Content: []*yaml.Node{mappingNode()},
	}, data, nil
}

// readNode reads the YAML file at path and returns its document root mapping
// node. Returns scaffold.ErrConfigNotFound when the file does not exist.
func readNode(path string) (*yaml.Node, error) {
	doc, _, err := readDoc(path)
	if err != nil {
		return nil, err
	}
	return doc.Content[0], nil
}

// mappingPairs iterates over a MappingNode's key/value pairs.
// Each call to fn receives the key node and its immediately following value
// node. fn should return false to stop iteration.
func mappingPairs(node *yaml.Node, fn func(key, val *yaml.Node) bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if !fn(node.Content[i], node.Content[i+1]) {
			return
		}
	}
}

// findKey returns the value node for key in the top-level mapping, or nil.
func findKey(root *yaml.Node, key string) *yaml.Node {
	var found *yaml.Node
	mappingPairs(root, func(k, v *yaml.Node) bool {
		if k.Value == key {
			found = v
			return false
		}
		return true
	})
	return found
}

// hasKey returns true when key exists at the top level of root.
func hasKey(root *yaml.Node, key string) bool {
	return findKey(root, key) != nil
}

// boolField returns the bool value at root[section][field], or false.
func boolField(root *yaml.Node, section, field string) bool {
	sec := findKey(root, section)
	if sec == nil {
		return false
	}
	val := findKey(sec, field)
	if val == nil {
		return false
	}
	var b bool
	_ = val.Decode(&b)
	return b
}

// intField returns the int value at root[section][field], or 0.
func intField(root *yaml.Node, section, field string) int {
	sec := findKey(root, section)
	if sec == nil {
		return 0
	}
	val := findKey(sec, field)
	if val == nil {
		return 0
	}
	var n int
	_ = val.Decode(&n)
	return n
}

// appendNode appends a key/value pair to a mapping node.
func appendNode(m *yaml.Node, key *yaml.Node, value *yaml.Node) {
	m.Content = append(m.Content, key, value)
}

// scalarNode creates a scalar yaml.Node.
func scalarNode(value, tag string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: value, Tag: tag}
}

// keyNode creates a scalar key node (tag !!str).
func keyNode(name string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Value: name, Tag: "!!str"}
}

// mappingNode creates an empty mapping node.
func mappingNode() *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
}

// sequenceNode creates a sequence node with string items.
func sequenceNode(items ...string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, item := range items {
		n.Content = append(n.Content, scalarNode(item, "!!str"))
	}
	return n
}

// headComment adds a YAML head comment to a node.
func headComment(n *yaml.Node, comment string) *yaml.Node {
	n.HeadComment = comment
	return n
}

// --------------------------------------------------------------------------
// Feature block builders
// --------------------------------------------------------------------------

// kratosComposeHost is the Docker Compose service name of the Kratos container
// in the stack `vibew generate` / `vibew bundle` emits. These URLs are consumed
// by the sidecar *inside* its own container, so they must resolve on the
// Compose network: "localhost" there is the sidecar itself, not Kratos (#1536).
const kratosComposeHost = "kratos"

// appendAuthBlock appends kratos and auth sections to the root mapping.
func appendAuthBlock(root *yaml.Node, b *DiffBuilder) {
	// kratos section
	kratosVal := mappingNode()
	appendNode(kratosVal, keyNode("public_url"), scalarNode("http://"+kratosComposeHost+":4433", "!!str"))
	appendNode(kratosVal, keyNode("admin_url"), scalarNode("http://"+kratosComposeHost+":4434", "!!str"))
	appendNode(root, headComment(keyNode("kratos"),
		"# Ory Kratos identity server\n"+
			"# Reached by the sidecar over the Docker Compose network, so the host is\n"+
			"# the kratos service name. Running the binary outside Docker? Use\n"+
			"# http://127.0.0.1:4433 / http://127.0.0.1:4434 instead."), kratosVal)
	recordAdds(b, "kratos", kratosVal)

	// auth section — mode is the single source of truth (ADR-065).
	// login_url is deliberately omitted: the middleware defaults to the
	// sidecar-relative /self-service/login/browser, which the auth plugin
	// proxies to Kratos. An absolute URL here would redirect browsers off
	// the sidecar to a port that is not published.
	authVal := mappingNode()
	appendNode(authVal, keyNode("mode"), scalarNode("kratos", "!!str"))
	appendNode(authVal, keyNode("session_cookie_name"), scalarNode("ory_kratos_session", "!!str"))
	publicPaths := sequenceNode("/health", "/ready")
	appendNode(authVal, keyNode("public_paths"), publicPaths)
	appendNode(root, headComment(keyNode("auth"), "# Authentication (Ory Kratos)"), authVal)
	recordAdds(b, "auth", authVal)
}

// appendRateLimitBlock appends a rate_limit section to root.
func appendRateLimitBlock(root *yaml.Node, b *DiffBuilder) {
	rl := mappingNode()
	appendNode(rl, keyNode("enabled"), scalarNode("true", "!!bool"))
	appendNode(rl, keyNode("trust_proxy_headers"), scalarNode("false", "!!bool"))

	perIP := mappingNode()
	appendNode(perIP, keyNode("requests_per_second"), scalarNode("10", "!!int"))
	appendNode(perIP, keyNode("burst"), scalarNode("20", "!!int"))
	appendNode(rl, keyNode("per_ip"), perIP)

	perUser := mappingNode()
	appendNode(perUser, keyNode("requests_per_second"), scalarNode("50", "!!int"))
	appendNode(perUser, keyNode("burst"), scalarNode("100", "!!int"))
	appendNode(rl, keyNode("per_user"), perUser)

	exemptPaths := sequenceNode("/health", "/ready")
	appendNode(rl, keyNode("exempt_paths"), exemptPaths)

	appendNode(root, headComment(keyNode("rate_limit"), "# Rate limiting"), rl)
	recordAdds(b, "rate_limit", rl)
}

// upsertTLSBlock sets tls.enabled = true plus domain/provider in root.
// If the tls key already exists, its fields are updated; otherwise the section
// is appended.
func upsertTLSBlock(root *yaml.Node, b *DiffBuilder, domain, provider string) {
	existing := findKey(root, "tls")
	if existing != nil {
		// Update existing tls section.
		setScalarTracked(existing, b, "tls", "enabled", "true", "!!bool")
		if domain != "" {
			upsertFieldTracked(existing, b, "tls", "domain", domain, "!!str")
		}
		if provider != "" {
			upsertFieldTracked(existing, b, "tls", "provider", provider, "!!str")
		}
		// storage_path defaults to /root/.local/share/caddy in config.Load
		// (matches the Docker volume mount). No need to set explicitly.
		return
	}

	tls := mappingNode()
	appendNode(tls, keyNode("enabled"), scalarNode("true", "!!bool"))
	appendNode(tls, keyNode("provider"), scalarNode(provider, "!!str"))
	appendNode(tls, keyNode("domain"), scalarNode(domain, "!!str"))
	appendNode(tls, keyNode("storage_path"), scalarNode("./data/caddy", "!!str"))
	appendNode(root, headComment(keyNode("tls"), "# TLS configuration"), tls)
	recordAdds(b, "tls", tls)
}

// upsertAdminBlock sets admin.enabled = true and appends a token placeholder.
func upsertAdminBlock(root *yaml.Node, b *DiffBuilder) {
	existing := findKey(root, "admin")
	if existing != nil {
		setScalarTracked(existing, b, "admin", "enabled", "true", "!!bool")
		return
	}

	admin := mappingNode()
	appendNode(admin, keyNode("enabled"), scalarNode("true", "!!bool"))
	appendNode(admin, keyNode("token"), scalarNode("${VIBEWARDEN_ADMIN_TOKEN}", "!!str"))
	appendNode(root, headComment(keyNode("admin"), "# Admin API"), admin)
	recordAdds(b, "admin", admin)
}

// appendMetricsBlock appends a metrics section to root.
func appendMetricsBlock(root *yaml.Node, b *DiffBuilder) {
	metrics := mappingNode()
	appendNode(metrics, keyNode("enabled"), scalarNode("true", "!!bool"))
	appendNode(metrics, keyNode("path"), scalarNode("/metrics", "!!str"))
	appendNode(root, headComment(keyNode("metrics"), "# Prometheus metrics"), metrics)
	recordAdds(b, "metrics", metrics)
}

// upsertWAFBlock sets waf.enabled = true plus mode in root. If the waf key
// already exists, its fields are updated; otherwise the section is appended.
func upsertWAFBlock(root *yaml.Node, b *DiffBuilder, mode string) {
	existing := findKey(root, "waf")
	if existing != nil {
		setScalarTracked(existing, b, "waf", "enabled", "true", "!!bool")
		if mode != "" {
			upsertFieldTracked(existing, b, "waf", "mode", mode, "!!str")
		}
		return
	}

	waf := mappingNode()
	appendNode(waf, keyNode("enabled"), scalarNode("true", "!!bool"))
	appendNode(waf, keyNode("mode"), scalarNode(mode, "!!str"))

	rules := mappingNode()
	appendNode(rules, keyNode("sqli"), scalarNode("true", "!!bool"))
	appendNode(rules, keyNode("xss"), scalarNode("true", "!!bool"))
	appendNode(rules, keyNode("path_traversal"), scalarNode("true", "!!bool"))
	appendNode(rules, keyNode("command_injection"), scalarNode("true", "!!bool"))
	appendNode(waf, keyNode("rules"), rules)

	appendNode(root, headComment(keyNode("waf"), "# Web Application Firewall"), waf)
	recordAdds(b, "waf", waf)
}

// upsertFieldTracked sets key to value in mapping m and records the change
// on b; if key does not exist, it is appended. The dotted path recorded on b
// is "prefix.key" (or "key" when prefix is empty).
// prefix is prepended to the dotted path when non-empty.
func upsertFieldTracked(m *yaml.Node, b *DiffBuilder, prefix, key, value, tag string) {
	found := false
	mappingPairs(m, func(k, v *yaml.Node) bool {
		if k.Value == key {
			before := v.Value
			v.Kind = yaml.ScalarNode
			v.Tag = tag
			v.Value = value
			v.Content = nil
			if b != nil && before != value {
				b.RecordChange(dotJoin(prefix, key), before, value)
			}
			found = true
			return false
		}
		return true
	})
	if !found {
		appendNode(m, keyNode(key), scalarNode(value, tag))
		if b != nil {
			b.RecordAdd(dotJoin(prefix, key), value)
		}
	}
}

// setScalarTracked sets key in mapping m to a scalar value and records the
// change on b. Unlike upsertFieldTracked it never inserts a missing key.
func setScalarTracked(m *yaml.Node, b *DiffBuilder, prefix, key, value, tag string) {
	mappingPairs(m, func(k, v *yaml.Node) bool {
		if k.Value == key {
			before := v.Value
			v.Kind = yaml.ScalarNode
			v.Tag = tag
			v.Value = value
			v.Content = nil
			if b != nil && before != value {
				b.RecordChange(dotJoin(prefix, key), before, value)
			}
			return false
		}
		return true
	})
}

// recordAdds walks a freshly-appended subtree and records every leaf as an
// addition on b. Non-scalar leaves are recorded with their RenderValue.
func recordAdds(b *DiffBuilder, prefix string, node *yaml.Node) {
	if b == nil || node == nil {
		return
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			k := node.Content[i].Value
			v := node.Content[i+1]
			path := dotJoin(prefix, k)
			if v.Kind == yaml.ScalarNode {
				b.RecordAdd(path, v.Value)
			} else {
				recordAdds(b, path, v)
			}
		}
	case yaml.SequenceNode:
		b.RecordAdd(prefix, RenderValue(node))
	case yaml.ScalarNode:
		b.RecordAdd(prefix, node.Value)
	}
}

// dotJoin concatenates a dotted path prefix with a key.
func dotJoin(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}
