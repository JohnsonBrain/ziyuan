package crawler

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ErrBlockedPrivateIP is returned when a target host resolves to a private or loopback IP address
var ErrBlockedPrivateIP = errors.New("SSRF protection: outbound request to private, loopback, or local IP is blocked")

type dnsCacheEntry struct {
	ip        net.IP
	expiresAt time.Time
}

// maxDNSCacheEntries caps the process-wide DNS cache. Entries are evicted deliberately
// rather than only when expired so memory stays bounded under heavy host churn.
const maxDNSCacheEntries = 1000

var (
	dnsCacheMu sync.RWMutex
	dnsCache   = make(map[string]dnsCacheEntry)
)

// LookupSafeIP checks and resolves a hostname to an SSRF-safe public IP with TTL caching,
// eliminating duplicate DNS lookups across concurrent scrapes and preventing DNS Rebinding (TOCTOU).
func LookupSafeIP(ctx context.Context, host string) (net.IP, error) {
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return nil, ErrBlockedPrivateIP
	}

	// 1. Literal IP string
	if directIP := net.ParseIP(host); directIP != nil {
		if IsPrivateIP(directIP) {
			return nil, ErrBlockedPrivateIP
		}
		return directIP, nil
	}

	// 2. Check memory TTL cache (5-minute sliding window)
	now := time.Now()
	dnsCacheMu.RLock()
	if entry, ok := dnsCache[lowerHost]; ok && now.Before(entry.expiresAt) {
		dnsCacheMu.RUnlock()
		return entry.ip, nil
	}
	dnsCacheMu.RUnlock()

	// 3. Resolve DNS
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("no IP addresses found for host")
	}

	var safeIP net.IP
	for _, ipAddr := range ips {
		if IsPrivateIP(ipAddr.IP) {
			return nil, ErrBlockedPrivateIP
		}
		if safeIP == nil {
			safeIP = ipAddr.IP
		}
	}

	// 4. Update cache with bounded capacity. Purging only expired entries is not enough:
	// a deployment that talks to many distinct media hosts (all still live) grows this
	// map without limit, so fall back to evicting the closest-to-expiry entries.
	dnsCacheMu.Lock()
	if len(dnsCache) >= maxDNSCacheEntries {
		for k, v := range dnsCache {
			if now.After(v.expiresAt) {
				delete(dnsCache, k)
			}
		}
		for len(dnsCache) >= maxDNSCacheEntries {
			var oldestKey string
			var oldestExp time.Time
			for k, v := range dnsCache {
				if oldestKey == "" || v.expiresAt.Before(oldestExp) {
					oldestKey, oldestExp = k, v.expiresAt
				}
			}
			if oldestKey == "" {
				break
			}
			delete(dnsCache, oldestKey)
		}
	}
	dnsCache[lowerHost] = dnsCacheEntry{
		ip:        safeIP,
		expiresAt: now.Add(5 * time.Minute),
	}
	dnsCacheMu.Unlock()

	return safeIP, nil
}

// IsPrivateIP checks if an IP belongs to private, loopback, link-local, or unspecified ranges
func IsPrivateIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip.IsPrivate() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		// 127.0.0.0/8, 0.0.0.0/8
		if ip4[0] == 127 || ip4[0] == 0 {
			return true
		}
		// 169.254.0.0/16 (AWS / link local / cloud metadata)
		if ip4[0] == 169 && ip4[1] == 254 {
			return true
		}
		// 100.64.0.0/10 (Carrier-grade NAT)
		if ip4[0] == 100 && (ip4[1]&0xc0) == 64 {
			return true
		}
	}
	return false
}

// IsDisallowedURL quickly checks if a raw URL string targets a private host or loopback address
func IsDisallowedURL(rawURL string) bool {
	if os.Getenv("ALLOW_PRIVATE_NETWORKS") == "true" {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return true
	}
	host := u.Hostname()
	if host == "" {
		return true
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".internal") {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil {
		return IsPrivateIP(ip)
	}
	return false
}

// IsConfiguredEnvProxy checks if the given target addr matches any explicitly configured
// environment proxy server (e.g., HTTP_PROXY, HTTPS_PROXY, ALL_PROXY).
// When an outbound proxy is intentionally configured by the operator, dialing the proxy
// itself must not be blocked by internal/loopback IP SSRF guards.
func IsConfiguredEnvProxy(addr string) bool {
	keys := []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"}
	for _, key := range keys {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" {
			continue
		}
		u, err := url.Parse(val)
		if err == nil && u.Host != "" {
			host := u.Host
			if !strings.Contains(host, ":") {
				if strings.EqualFold(u.Scheme, "https") {
					host += ":443"
				} else {
					host += ":80"
				}
			}
			if strings.EqualFold(host, addr) {
				return true
			}
		}
	}
	return false
}

// ssrfPostureOnce ensures the SSRF posture notice is emitted only once per process.
var ssrfPostureOnce sync.Once

// LogSSRFPosture emits a one-time startup notice when SSRF protections are relaxed,
// either because ALLOW_PRIVATE_NETWORKS disables the checks outright or because an
// outbound proxy exempts its own address from the dial-level guard.
func LogSSRFPosture() {
	ssrfPostureOnce.Do(func() {
		if os.Getenv("ALLOW_PRIVATE_NETWORKS") == "true" {
			slog.Warn("SSRF protections disabled via ALLOW_PRIVATE_NETWORKS; outbound requests may target private/loopback addresses")
		}
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
			if strings.TrimSpace(os.Getenv(k)) != "" {
				slog.Warn("outbound proxy configured; proxy address is exempt from dial-level SSRF checks", "proxy_env", strings.ToUpper(k))
				break
			}
		}
	})
}

// NewHTTPClient creates an optimized HTTP client for CMS scraping with SSRF protection
func NewHTTPClient(timeout time.Duration) *http.Client {
	allowPrivate := os.Getenv("ALLOW_PRIVATE_NETWORKS") == "true"
	LogSSRFPosture()

	baseDialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	dialContext := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if !allowPrivate && !IsConfiguredEnvProxy(addr) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid address format: %w", err)
			}

			safeIP, err := LookupSafeIP(ctx, host)
			if err != nil {
				return nil, err
			}

			// Directly dial the validated safe IP to eliminate TOCTOU and redundant DNS lookups
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(safeIP.String(), port))
		}

		return baseDialer.DialContext(ctx, network, addr)
	}

	newTransport := func(insecureTLS bool) *http.Transport {
		return &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           dialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          300,
			MaxIdleConnsPerHost:   20,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			DisableKeepAlives:     false,
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: insecureTLS,
			},
		}
	}

	return &http.Client{
		// Certificates are verified first; the unverified fallback only kicks in for the
		// specific hosts that cannot present a valid chain (common for CMS media hosts).
		Transport: NewTLSFallbackTransport(newTransport(false), newTransport(true)),
		Timeout:   timeout,
	}
}
