package telegram

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"kindell_send_tg_bot/src/internal/config"
)

// Keep proxy configuration local to Bot API calls and Telegram file downloads.
func telegramTransport(proxy config.TelegramProxy) (*http.Transport, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if proxy.URL == "" {
		if proxy.Username != "" || proxy.Password != "" {
			return nil, errors.New("telegram.proxy.url is required when proxy credentials are set")
		}
		return transport, nil
	}
	u, err := url.Parse(proxy.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("telegram.proxy.url must contain a scheme and host, with optional port; configure credentials separately")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, errors.New("telegram.proxy.url must use http, https, socks5 or socks5h")
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid telegram.proxy.url port")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, errors.New("invalid telegram.proxy.url port")
		}
	}
	if proxy.Password != "" && proxy.Username == "" {
		return nil, errors.New("telegram.proxy.username is required with a proxy password")
	}
	if proxy.Username != "" {
		u.User = url.UserPassword(proxy.Username, proxy.Password)
	}
	transport.Proxy = http.ProxyURL(u)
	return transport, nil
}
