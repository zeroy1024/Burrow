package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

type Config struct {
	RDP              *RDPOptions   `json:"rdp,omitempty"`
	VNC              *VNCOptions   `json:"vnc,omitempty"`
	Gateway          string        `json:"gateway,omitempty"`
	GatewayRoute     *[]GatewayHop `json:"gatewayRoute,omitempty"`
	ID               string        `json:"id"`
	Auth             string        `json:"auth"`
	KeyID            string        `json:"keyId,omitempty"`
	PortEdited       bool          `json:"portEdited"`
	SSH              *SSHOptions   `json:"ssh,omitempty"`
	Files            *FileOptions  `json:"files,omitempty"`
	PasswordSaved    bool          `json:"passwordSaved,omitempty"`
	PasswordRevision string        `json:"passwordRevision,omitempty"`
	LegacyAlgorithms bool          `json:"legacyAlgorithms,omitempty"`
	CreatedAt        time.Time     `json:"createdAt"`
	UpdatedAt        time.Time     `json:"updatedAt"`
}

type SSHOptions struct {
	KeepAlive   int      `json:"keepAlive"`             // TCP keepalive seconds
	HealthCheck int      `json:"healthCheck,omitempty"` // SSH health-check seconds; zero is off
	InitCommand string   `json:"initCommand,omitempty"`
	TermScheme  string   `json:"termScheme,omitempty"`
	Env         []string `json:"env,omitempty"`
	// Platform pins the remote system; empty detects it on connect.
	Platform string        `json:"platform,omitempty"`
	Forwards []ForwardRule `json:"forwards,omitempty"`
}

type FileOptions struct {
	RemoteDir string `json:"remoteDir,omitempty"`
	LocalDir  string `json:"localDir,omitempty"`
	Encoding  string `json:"encoding"`
	FTPMode   string `json:"ftpMode,omitempty"`
	FTPTLS    string `json:"ftpTls,omitempty"`
}

type Endpoint struct {
	Config
	Protocol string `json:"protocol"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	User     string `json:"user"`
	GroupID  int    `json:"groupId"`
	Order    int    `json:"order"`
	OS       int    `json:"os"`
	System   string `json:"system,omitempty"`
}

type SOCKSGateway struct {
	Address          string `json:"address"`
	Port             int    `json:"port"`
	Username         string `json:"username,omitempty"`
	PasswordSaved    bool   `json:"passwordSaved,omitempty"`
	PasswordRevision string `json:"passwordRevision,omitempty"`
}

// Captured routes contain endpoint and credential references, never passwords.
// A non-nil empty route means explicitly captured direct access.
type GatewayHop struct {
	ID    string           `json:"id"`
	Name  string           `json:"name"`
	Kind  string           `json:"kind"`
	SSH   *Endpoint        `json:"ssh,omitempty"`
	SOCKS *SOCKSGateway    `json:"socks,omitempty"`
	Mesh  *MeshConfig      `json:"mesh,omitempty"`
	WG    *WireGuardConfig `json:"wireguard,omitempty"`
}

const DefaultForwardListenHost = "127.0.0.1"

type ForwardRule struct {
	ID         string `json:"id"`
	Name       string `json:"name,omitempty"`
	ListenHost string `json:"listenHost,omitempty"`
	LocalPort  int    `json:"localPort"`
	TargetHost string `json:"targetHost,omitempty"`
	TargetPort int    `json:"targetPort,omitempty"`
	SOCKS      bool   `json:"socks,omitempty"`
}

// ForwardTarget validates an IP or ASCII/Punycode hostname destination without
// resolving it on the client. Callers accepting Unicode IDN input must convert
// it to ASCII Punycode before storing it in a ForwardRule.
func ForwardTarget(host string, port int) (string, error) {
	host = strings.TrimSpace(host)
	if port < 1 || port > 65535 || host == "" || strings.ContainsAny(host, "/\\@?#") ||
		strings.IndexFunc(host, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return "", errcode.New("forwardInvalidTarget")
	}
	bracketed := strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]")
	if bracketed {
		host = host[1 : len(host)-1]
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" || (bracketed && addr.Is4()) {
			return "", errcode.New("forwardInvalidTarget")
		}
		return net.JoinHostPort(host, strconv.Itoa(port)), nil
	}
	if bracketed || len(host) > 253 || strings.ContainsAny(host, ":[]") {
		return "", errcode.New("forwardInvalidTarget")
	}
	trimmed := strings.TrimSuffix(host, ".")
	if trimmed == "" {
		return "", errcode.New("forwardInvalidTarget")
	}
	for _, label := range strings.Split(trimmed, ".") {
		if len(label) < 1 || len(label) > 63 || !hostnamePattern.MatchString(label) {
			return "", errcode.New("forwardInvalidTarget")
		}
	}
	return net.JoinHostPort(strings.ToLower(host), strconv.Itoa(port)), nil
}

func (r ForwardRule) Target() (string, error) {
	if r.SOCKS {
		return "", nil
	}
	return ForwardTarget(r.TargetHost, r.TargetPort)
}

func (r ForwardRule) EffectiveListenHost() string {
	if r.ListenHost == "" {
		return DefaultForwardListenHost
	}
	return r.ListenHost
}

func ParseForwardListenIP(value string) (netip.Addr, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		value = value[1 : len(value)-1]
	}
	ip, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}, errcode.New("forwardInvalidListenHost")
	}
	return ip.Unmap(), nil
}

func (r ForwardRule) BindAddress() (netip.AddrPort, error) {
	if r.LocalPort < 1024 || r.LocalPort > 65535 {
		return netip.AddrPort{}, errcode.New("forwardInvalidLocalPort")
	}
	ip, err := ParseForwardListenIP(r.EffectiveListenHost())
	if err != nil {
		return netip.AddrPort{}, err
	}
	if r.SOCKS && !ip.IsLoopback() {
		return netip.AddrPort{}, errcode.New("forwardInvalidListenHost")
	}
	return netip.AddrPortFrom(ip, uint16(r.LocalPort)), nil
}

func (r ForwardRule) LocalAddress() string {
	bind, _ := r.BindAddress()
	return bind.String()
}

func (r ForwardRule) Kind() string {
	if r.SOCKS {
		return "socks"
	}
	return "local"
}

func (r ForwardRule) Title() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Kind()
}

func RouteIdentity(route []GatewayHop, scope string, sshStep func(int) (Endpoint, string, string)) string {
	var identity strings.Builder
	fmt.Fprintf(&identity, "%q\n", scope)
	sshIndex := 0
	for _, hop := range route {
		fmt.Fprintf(&identity, "%q %q\n", hop.ID, hop.Kind)
		switch hop.Kind {
		case "easytier", "zerotier", "tailscale":
			data, _ := json.Marshal(hop.Mesh)
			fmt.Fprintf(&identity, "%s\n", data)
		case "wireguard":
			if hop.WG != nil {
				data, _ := json.Marshal(hop.WG)
				fmt.Fprintf(&identity, "%s\n", data)
			}
		case "socks5":
			if hop.SOCKS != nil {
				s := hop.SOCKS
				fmt.Fprintf(&identity, "%q %d %q %t %q\n", s.Address, s.Port, s.Username, s.PasswordSaved, s.PasswordRevision)
			}
		case "ssh":
			var h Endpoint
			var secretID, fingerprint string
			if sshStep != nil {
				h, secretID, fingerprint = sshStep(sshIndex)
			} else if hop.SSH != nil {
				h = *hop.SSH
			}
			sshIndex++
			keepalive, healthCheck := 0, 0
			if h.SSH != nil {
				keepalive = h.SSH.KeepAlive
				healthCheck = h.SSH.HealthCheck
			}
			fmt.Fprintf(&identity, "%q %q %d %q %q %q %t %q %t %d %d %q %q\n",
				h.ID, h.Host, h.Port, h.User, h.Auth, h.KeyID,
				h.PasswordSaved, h.PasswordRevision, h.LegacyAlgorithms, keepalive, healthCheck, secretID, fingerprint)
		}
	}
	return identity.String()
}

func SameRoute(left, right *[]GatewayHop) bool {
	if (left == nil) != (right == nil) {
		return false
	}
	if left == nil {
		return true
	}
	identity := func(route []GatewayHop) string {
		var steps []*Endpoint
		for _, hop := range route {
			if hop.Kind == "ssh" {
				steps = append(steps, hop.SSH)
			}
		}
		return RouteIdentity(route, "", func(i int) (Endpoint, string, string) {
			if i < 0 || i >= len(steps) || steps[i] == nil {
				return Endpoint{}, "", ""
			}
			return *steps[i], "", ""
		})
	}
	return identity(*left) == identity(*right)
}

// HostFactsKey computes the canonical SHA-256 cache key for a host reached
// through route in exact hop order, excluding credentials and credential
// revisions so refreshing facts never invalidates connection plans.
func HostFactsKey(route []GatewayHop, target Endpoint) string {
	var b strings.Builder
	for _, hop := range route {
		if hop.Mesh != nil {
			cfg := *hop.Mesh
			cfg.CredentialRevision = ""
			cfg.SecretSaved = false
			data, _ := json.Marshal(cfg)
			fmt.Fprintf(&b, "%s %s\n", hop.Kind, data)
		}
		if hop.WG != nil {
			cfg := *hop.WG
			cfg.CredentialRevision = ""
			data, _ := json.Marshal(cfg)
			fmt.Fprintf(&b, "wireguard %s\n", data)
		}
		if hop.SOCKS != nil {
			fmt.Fprintf(&b, "socks5 %q %d\n", hop.SOCKS.Address, hop.SOCKS.Port)
		}
		if hop.Kind == "ssh" && hop.SSH != nil {
			h := *hop.SSH
			fmt.Fprintf(&b, "%q %q %d %q\n", h.ID, h.Host, h.Port, h.User)
		}
	}
	fmt.Fprintf(&b, "%q %q %d %q\n", target.ID, target.Host, target.Port, target.User)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// System IDs are stored in endpoint snapshots. Append new values before SystemCount.
const (
	SystemUbuntu = iota
	SystemDebian
	SystemCentOS
	SystemAlpine
	SystemFedora
	SystemLinux
	SystemArch
	SystemMacOS
	SystemWindows
	SystemRedHat
	SystemRockyLinux
	SystemAlmaLinux
	SystemOpenSUSE
	SystemKali
	SystemLinuxMint
	SystemRaspberryPiOS
	SystemDeepin
	SystemFreeBSD
	SystemCount
)

var (
	hostnamePattern    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?$`)
	environmentPattern = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]*=[^\\r\\n\\x00]*$")
)

const maxGatewayHops = 16

func ValidHost(value string) bool {
	if value == "" || strings.IndexFunc(value, unicode.IsSpace) >= 0 || strings.ContainsAny(value, "\r\n\x00") {
		return false
	}
	if strings.HasPrefix(value, "[") || strings.HasSuffix(value, "]") {
		if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
			return false
		}
		ip := net.ParseIP(value[1 : len(value)-1])
		return ip != nil && ip.To4() == nil
	}
	if net.ParseIP(value) != nil {
		return true
	}
	if len(value) > 253 || strings.ContainsAny(value, ":[]/") {
		return false
	}
	value = strings.TrimSuffix(value, ".")
	for _, label := range strings.Split(value, ".") {
		if len(label) > 63 || !hostnamePattern.MatchString(label) {
			return false
		}
	}
	return true
}

// NormalizeHost trims surrounding whitespace and strips brackets from a valid
// bracketed IPv6 literal so callers pass canonical hosts to net.JoinHostPort.
func NormalizeHost(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		inner := value[1 : len(value)-1]
		if ip := net.ParseIP(inner); ip != nil && ip.To4() == nil {
			return inner
		}
	}
	return value
}

func ValidEnvironmentEntry(entry string) bool {
	return environmentPattern.MatchString(entry)
}

func validateEnvVars(env []string) error {
	for _, entry := range env {
		if !ValidEnvironmentEntry(entry) {
			return errors.New("invalid SSH environment variable")
		}
	}
	return nil
}

func (config Config) Validate(protocol string, keyIDs map[string]bool) error {
	if err := config.validateDesktop(protocol); err != nil {
		return err
	}
	if config.ID == "" {
		return errors.New("empty session id")
	}
	if !slices.Contains([]string{"password", "key", "agent", "anonymous"}, config.Auth) {
		return errors.New("invalid authentication method")
	}
	if protocol == "ftp" && config.Auth != "password" && config.Auth != "anonymous" {
		return errors.New("invalid FTP authentication method")
	}
	if protocol != "ftp" && config.Auth == "anonymous" {
		return errors.New("anonymous authentication requires FTP")
	}
	if config.Auth == "key" && !keyIDs[config.KeyID] {
		return errors.New("session references a missing private key")
	}
	if options := config.SSH; options != nil {
		if options.KeepAlive < 0 || options.KeepAlive > 3600 {
			return errors.New("invalid keepalive interval")
		}
		if options.HealthCheck < 0 || options.HealthCheck > 3600 {
			return errcode.New("sshHealthCheckInvalid")
		}
		if !validPlatformOverride(options.Platform) {
			return errors.New("invalid remote platform")
		}
		if err := validateForwardRules(options.Forwards); err != nil {
			return err
		}
		if err := validateEnvVars(options.Env); err != nil {
			return err
		}
	}
	if config.GatewayRoute != nil {
		if err := validateRouteFor(config.ID, *config.GatewayRoute); err != nil {
			return err
		}
	}
	if options := config.Files; options != nil {
		if !slices.Contains([]string{"UTF-8", "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "ISO-8859-1"}, options.Encoding) {
			return errors.New("invalid filename encoding")
		}
		if protocol == "ftp" && (!slices.Contains([]string{"passive", "active"}, options.FTPMode) || !slices.Contains([]string{"none", "explicit", "implicit"}, options.FTPTLS)) {
			return errors.New("invalid FTP options")
		}
	}
	return nil
}

func validPlatformOverride(platform string) bool {
	return platform == "" || slices.Contains(PlatformOverrides, Platform(platform))
}
func validateForwardRules(rules []ForwardRule) error {
	ids := make(map[string]bool, len(rules))
	for _, rule := range rules {
		if rule.ID == "" || ids[rule.ID] {
			return errors.New("invalid or duplicate forwarding rule id")
		}
		ids[rule.ID] = true
		if _, err := rule.BindAddress(); err != nil {
			return err
		}
		if _, err := rule.Target(); err != nil {
			return err
		}
	}
	return nil
}
func ValidateTransferEndpoint(endpoint Endpoint, files bool) error {
	if strings.TrimSpace(endpoint.Name) == "" || !ValidHost(endpoint.Host) ||
		strings.ContainsAny(endpoint.Host+endpoint.User, "\r\n\x00") || endpoint.Port < 1 || endpoint.Port > 65535 ||
		endpoint.ID == "" || endpoint.OS < 0 || endpoint.OS >= SystemCount {
		return errcode.New("messageInvalidTransferSessionSnapshot")
	}
	if files && endpoint.Protocol != "sftp" && endpoint.Protocol != "ftp" ||
		!files && endpoint.Protocol != "" && endpoint.Protocol != "sftp" {
		return errcode.New("messageInvalidTransferSessionProtocol")
	}
	if !slices.Contains([]string{"password", "key", "agent", "anonymous"}, endpoint.Auth) ||
		endpoint.Protocol == "ftp" && endpoint.Auth != "password" && endpoint.Auth != "anonymous" ||
		endpoint.Protocol != "ftp" && endpoint.Auth == "anonymous" {
		return errcode.New("messageInvalidTransferAuthenticationMethod")
	}
	if endpoint.Auth == "key" && (endpoint.KeyID == "" || endpoint.KeyID == "." || endpoint.KeyID == ".." ||
		filepath.Base(endpoint.KeyID) != endpoint.KeyID) {
		return errcode.New("messageInvalidTransferPrivateKeyReference")
	}
	if options := endpoint.SSH; options != nil {
		if options.KeepAlive < 0 || options.KeepAlive > 3600 {
			return errcode.New("messageInvalidTransferKeepalive")
		}
		if options.HealthCheck < 0 || options.HealthCheck > 3600 {
			return errcode.New("sshHealthCheckInvalid")
		}
		if !validPlatformOverride(options.Platform) {
			return errcode.New("messageInvalidTransferRemoteSystem")
		}
		if err := validateForwardRules(options.Forwards); err != nil {
			return err
		}
		if err := validateEnvVars(options.Env); err != nil {
			return err
		}
	}
	if options := endpoint.Files; options != nil {
		if !slices.Contains([]string{"UTF-8", "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "ISO-8859-1"}, options.Encoding) {
			return errcode.New("messageInvalidTransferFilenameEncoding")
		}
		if endpoint.Protocol == "ftp" && (!slices.Contains([]string{"none", "explicit", "implicit"}, options.FTPTLS) ||
			!slices.Contains([]string{"passive", "active"}, options.FTPMode)) {
			return errcode.New("messageInvalidFtpTransferOptions")
		}
	}
	if endpoint.GatewayRoute != nil {
		return validateRouteFor(endpoint.ID, *endpoint.GatewayRoute)
	}
	return nil
}

func SameTransferEndpoint(left, right Endpoint) bool {
	return left.Host == right.Host && left.Port == right.Port && left.User == right.User &&
		left.Auth == right.Auth && left.KeyID == right.KeyID && left.ID == right.ID
}

func validateRouteFor(targetID string, route []GatewayHop) error {
	if err := ValidateRoute(route); err != nil {
		return err
	}
	if targetID != "" {
		for _, hop := range route {
			if hop.Kind == "ssh" && hop.SSH != nil && hop.SSH.ID == targetID {
				return errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop")
			}
		}
	}
	return nil
}

func ValidateRoute(route []GatewayHop) error {
	if len(route) > maxGatewayHops {
		return errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop")
	}
	seen := map[string]bool{}
	seenSSH := map[string]bool{}
	for index, hop := range route {
		if hop.ID == "" || seen[hop.ID] {
			return errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop")
		}
		seen[hop.ID] = true
		if IsMesh(hop.Kind) != (hop.Mesh != nil) {
			return errcode.New("meshInvalidConfig")
		}
		switch hop.Kind {
		case "easytier", "zerotier", "tailscale":
			if index != 0 || hop.WG != nil || hop.SOCKS != nil || hop.SSH != nil {
				return errcode.New("meshRouteFirst")
			}
			if err := hop.Mesh.Validate(hop.Kind); err != nil {
				return err
			}
		case "ssh":
			if hop.SSH == nil || hop.SOCKS != nil || hop.WG != nil || hop.SSH.Protocol != "" || hop.SSH.GatewayRoute != nil {
				return errcode.New("messageInvalidSshGatewaySnapshot")
			}
			if err := ValidateTransferEndpoint(*hop.SSH, false); err != nil {
				return err
			}
			if seenSSH[hop.SSH.ID] {
				return errcode.New("messageInvalidGatewaySnapshotIdOrRoutingLoop")
			}
			seenSSH[hop.SSH.ID] = true
		case "socks5":
			if hop.SSH != nil || hop.SOCKS == nil || hop.WG != nil {
				return errcode.New("messageInvalidSocks5GatewaySnapshot")
			}
			if err := ValidateSOCKS(*hop.SOCKS); err != nil {
				return err
			}
		case "wireguard":
			if index != 0 || hop.WG == nil || hop.SSH != nil || hop.SOCKS != nil {
				return errcode.New("wgRouteFirst")
			}
			if err := ValidateWireGuard(*hop.WG); err != nil {
				return err
			}
		default:
			return errcode.New("messageUnknownGatewaySnapshotType")
		}
	}
	return nil
}

func ValidateSOCKS(s SOCKSGateway) error {
	if !ValidHost(s.Address) || s.Port < 1 || s.Port > 65535 {
		return errcode.New("messageInvalidSocks5AddressOrPort")
	}
	if len(s.Username) > 255 || s.PasswordSaved && (s.Username == "" || s.PasswordRevision == "") {
		return errcode.New("messageInvalidSocks5AuthenticationInformation")
	}
	return nil
}

func ValidateWireGuard(config WireGuardConfig) error {
	if config.CredentialRevision == "" {
		return errcode.New("wgMissingPrivateKey")
	}
	return config.Validate()
}
