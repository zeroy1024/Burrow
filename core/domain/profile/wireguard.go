package profile

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type WireGuardConfig struct {
	Endpoint           string   `json:"endpoint"`
	PublicKey          string   `json:"publicKey"`
	ClientPublicKey    string   `json:"clientPublicKey"`
	Addresses          []string `json:"addresses"`
	AllowedIPs         []string `json:"allowedIPs"`
	DNS                []string `json:"dns,omitempty"`
	MTU                int      `json:"mtu"`
	Keepalive          int      `json:"keepalive,omitempty"`
	ListenPort         int      `json:"listenPort,omitempty"`
	CredentialRevision string   `json:"credentialRevision"`
}

func DecodeWireGuardKey(value string) ([]byte, error) {
	if len(value) != 44 {
		return nil, errcode.New("wgInvalidKey")
	}
	key, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(key) != 32 {
		clear(key)
		return nil, errcode.New("wgInvalidKey")
	}
	var nonzero byte
	for _, b := range key {
		nonzero |= b
	}
	if nonzero == 0 {
		clear(key)
		return nil, errcode.New("wgInvalidKey")
	}
	return key, nil
}

func WireGuardPublicKey(private string) (string, error) {
	key, err := DecodeWireGuardKey(private)
	if err != nil {
		return "", err
	}
	defer clear(key)
	secret, err := ecdh.X25519().NewPrivateKey(key)
	if err != nil {
		return "", errcode.New("wgInvalidKey")
	}
	return base64.StdEncoding.EncodeToString(secret.PublicKey().Bytes()), nil
}

func GenerateWireGuardKey() (string, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	data := key.Bytes()
	defer clear(data)
	return base64.StdEncoding.EncodeToString(data), nil
}

func (c WireGuardConfig) Validate() error {
	for _, value := range []string{c.PublicKey, c.ClientPublicKey} {
		key, err := DecodeWireGuardKey(value)
		if err != nil {
			return err
		}
		clear(key)
	}
	if c.PublicKey == c.ClientPublicKey {
		return errcode.New("wgSameKeys")
	}
	host, port, err := net.SplitHostPort(c.Endpoint)
	number, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || strings.TrimSpace(host) == "" || strings.ContainsAny(host, "\r\n\t /\\") ||
		number < 1 || number > 65535 || port != strconv.Itoa(number) {
		return errcode.New("wgInvalidEndpoint")
	}
	if len(c.Addresses) == 0 {
		return errcode.New("wgInvalidAddress")
	}
	seen := map[netip.Addr]bool{}
	var hasV4, hasV6 bool
	for _, value := range c.Addresses {
		prefix, err := netip.ParsePrefix(value)
		addr := prefix.Addr().Unmap()
		if err != nil || addr.IsUnspecified() || addr.IsMulticast() || seen[addr] {
			return errcode.New("wgInvalidAddress")
		}
		seen[addr] = true
		if addr.Is4() {
			hasV4 = true
		} else if addr.Is6() {
			hasV6 = true
		}
	}
	if len(c.AllowedIPs) == 0 {
		return errcode.New("wgInvalidAllowedIPs")
	}
	for _, value := range c.AllowedIPs {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return errcode.New("wgInvalidAllowedIPs")
		}
		if prefix.Addr().Is4In6() && prefix.Bits() < 96 {
			return errcode.New("wgInvalidAllowedIPs")
		}
	}
	for _, value := range c.DNS {
		address, err := netip.ParseAddr(value)
		if err != nil {
			return errcode.New("wgInvalidDNS")
		}
		address = address.Unmap()
		if address.IsUnspecified() || address.IsMulticast() || address.Zone() != "" {
			return errcode.New("wgInvalidDNS")
		}
		if (address.Is4() && !hasV4) || (address.Is6() && !hasV6) {
			return errcode.New("wgInvalidDNS")
		}
		if !c.Allows(address) {
			return errcode.New("wgDNSOutsideAllowedIPs")
		}
	}
	if c.MTU < 1280 || c.MTU > MaxWireGuardMTU {
		return errcode.New("wgInvalidMTU")
	}
	if c.Keepalive < 0 || c.Keepalive > 65535 {
		return errcode.New("wgInvalidKeepalive")
	}
	if c.ListenPort < 0 || c.ListenPort > 65535 {
		return errcode.New("wgInvalidListenPort")
	}
	return nil
}

func (c WireGuardConfig) Allows(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsValid() {
		return false
	}
	for _, value := range c.AllowedIPs {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			continue
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				continue
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func (c WireGuardConfig) Identity() string { return c.ClientPublicKey + "/" + c.PublicKey }

func (cfg WireGuardConfig) Clone() WireGuardConfig {
	cfg.Addresses = slices.Clone(cfg.Addresses)
	cfg.AllowedIPs = slices.Clone(cfg.AllowedIPs)
	cfg.DNS = slices.Clone(cfg.DNS)
	return cfg
}
