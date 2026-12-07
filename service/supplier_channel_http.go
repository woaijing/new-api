package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

var errSupplierUpstreamAddress = errors.New("upstream address blocked by supplier policy")
var supplierCGNAT = netip.MustParsePrefix("100.64.0.0/10")
var supplierThisNetwork = netip.MustParsePrefix("0.0.0.0/8")

func supplierHostIPs(ctx context.Context, host string, allowExemption bool) ([]netip.Addr, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errSupplierUpstreamAddress
	}
	if allowExemption && slices.Contains(model.GetSupplierChannelPolicy().ExemptHosts, host) {
		return ips, nil
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" ||
			supplierCGNAT.Contains(ip) || supplierThisNetwork.Contains(ip) ||
			ip == netip.MustParseAddr("168.63.129.16") || ip == netip.MustParseAddr("100.100.100.200") ||
			ip == netip.MustParseAddr("255.255.255.255") {
			return nil, errSupplierUpstreamAddress
		}
	}
	return ips, nil
}

func validSupplierURL(target *url.URL) bool {
	return target.Hostname() != "" && target.User == nil && target.Opaque == "" &&
		(target.Scheme == "https" || target.Scheme == "http" && model.GetSupplierChannelPolicy().AllowHTTP)
}

func ValidateSupplierUpstream(ctx context.Context, address string) error {
	target, err := url.Parse(address)
	if err != nil || !validSupplierURL(target) || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" {
		return errSupplierUpstreamAddress
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = supplierHostIPs(ctx, target.Hostname(), true)
	return err
}

func DialSupplierUpstream(ctx context.Context, network, address string) (net.Conn, error) {
	return dialSupplierUpstream(ctx, network, address, true)
}

func dialSupplierUpstream(ctx context.Context, network, address string, allowExemption bool) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errSupplierUpstreamAddress
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ips, err := supplierHostIPs(ctx, host, allowExemption)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{KeepAlive: 30 * time.Second}
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
	}
	return nil, errors.New("could not connect to supplier upstream")
}

type supplierTransport struct {
	public *http.Transport
	exempt *http.Transport
}

func (t supplierTransport) CloseIdleConnections() {
	t.public.CloseIdleConnections()
	t.exempt.CloseIdleConnections()
}

func (t supplierTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !validSupplierURL(req.URL) {
		return nil, errSupplierUpstreamAddress
	}
	transport := t.public
	host := strings.ToLower(strings.TrimSuffix(req.URL.Hostname(), "."))
	if slices.Contains(model.GetSupplierChannelPolicy().ExemptHosts, host) {
		transport = t.exempt
	}
	request := req.Clone(req.Context())
	request.Header.Del("Accept-Encoding")
	response, err := transport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	key := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	if key == "" {
		key = req.Header.Get("x-api-key")
	}
	if key == "" {
		key = req.Header.Get("x-goog-api-key")
	}
	if key == "" {
		return response, nil
	}
	if encoding := response.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		response.Body.Close()
		return nil, errors.New("unsupported supplier upstream content encoding")
	}
	for name, values := range response.Header {
		for i, value := range values {
			values[i] = strings.ReplaceAll(value, key, "[REDACTED]")
		}
		response.Header[name] = values
	}
	response.Header.Del("Content-Length")
	response.ContentLength = -1
	response.Body = &supplierRedactedBody{ReadCloser: response.Body, key: []byte(key)}
	return response, nil
}

var supplierHTTPClient = sync.OnceValue(func() *http.Client {
	transport := newRelayHTTPTransport()
	transport.Proxy = nil
	transport.DialTLSContext = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialSupplierUpstream(ctx, network, address, false)
	}
	transport.TLSClientConfig = nil
	exempt := transport.Clone()
	exempt.DisableKeepAlives = true
	exempt.DialContext = DialSupplierUpstream
	client := newRelayHTTPClient(supplierTransport{public: transport, exempt: exempt})
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		// Never forward credentials to a different origin, even if it is public.
		if len(via) >= 10 || !validSupplierURL(req.URL) ||
			req.URL.Scheme != via[0].URL.Scheme || req.URL.Host != via[0].URL.Host {
			return errSupplierUpstreamAddress
		}
		return nil
	}
	return client
})

func GetChannelHTTPClient(supplier bool, settings dto.ChannelSettings) (*http.Client, error) {
	if supplier {
		return supplierHTTPClient(), nil
	}
	return GetHttpClientWithProxySettings(settings.Proxy, settings)
}

type supplierRedactedBody struct {
	io.ReadCloser
	key     []byte
	tail    []byte
	ready   []byte
	readErr error
}

func (body *supplierRedactedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(body.ready) == 0 && body.readErr == nil {
		n, err := body.ReadCloser.Read(p)
		data := p[:n]
		if len(body.tail) > 0 {
			data = append(body.tail, data...)
		}
		body.tail = nil
		end := 0
		for {
			index := bytes.Index(data[end:], body.key)
			if index < 0 {
				break
			}
			end += index + len(body.key)
		}
		cut := len(data)
		if err == nil {
			// Keep any suffix that might complete a credential in the next read.
			for i := max(end, len(data)-len(body.key)+1); i < len(data); i++ {
				if bytes.HasPrefix(body.key, data[i:]) {
					cut = i
					body.tail = bytes.Clone(data[i:])
					break
				}
			}
		}
		body.readErr = err
		if end == 0 && cut > 0 && cut <= len(p) {
			return copy(p, data[:cut]), nil
		}
		body.ready = bytes.ReplaceAll(data[:cut], body.key, []byte("[REDACTED]"))
		if n == 0 && err == nil {
			return 0, nil
		}
	}
	if len(body.ready) != 0 {
		n := copy(p, body.ready)
		body.ready = body.ready[n:]
		return n, nil
	}
	return 0, body.readErr
}
