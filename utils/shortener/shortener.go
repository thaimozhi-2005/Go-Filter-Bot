// Universal URL Shortener - supports gplinks, linkshortify, babylinks, get2shortlinks, mdisk, arolink and more

package shortener

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Jisin0/Go-Filter-Bot/utils/config"
)

var client = &http.Client{Timeout: 10 * time.Second}

// urlCache caches shortened URLs to avoid repeated API calls
var (
	urlCache   = make(map[string]string)
	urlCacheMu sync.RWMutex
)

// apiResponse covers response fields used by different shortener services
type apiResponse struct {
	Status     string `json:"status"`
	// Most common field names across different APIs
	ShortenedURL string `json:"shortenedUrl"`
	ShortLink    string `json:"short_link"`
	ShortURL     string `json:"short_url"`
	ShortenURL   string `json:"shorten_url"`
	Result       string `json:"result"`
	URL          string `json:"url"`
	Shortlink    string `json:"shortlink"`
	// Error fields
	Message string `json:"message"`
	Error   string `json:"error"`
}

// Shorten shortens a URL using the configured shortener API.
// Compatible with: gplinks, linkshortify, babylinks, get2shortlinks, mdisk, arolink
// and any service that uses the standard ?api=KEY&url=TARGET format.
// Returns the original URL unchanged if shortener is not configured.
func Shorten(longURL string) string {
	if config.ShortenerAPI == "" || config.ShortenerURL == "" {
		return longURL
	}

	// Check cache first
	urlCacheMu.RLock()
	if cached, ok := urlCache[longURL]; ok {
		urlCacheMu.RUnlock()
		return cached
	}
	urlCacheMu.RUnlock()

	short, err := callAPI(longURL)
	if err != nil {
		fmt.Printf("shortener: %v\n", err)
		return longURL
	}

	// Cache the result
	urlCacheMu.Lock()
	urlCache[longURL] = short
	urlCacheMu.Unlock()

	return short
}

// callAPI makes the actual HTTP request to the shortener API.
// The standard format used by gplinks, linkshortify, babylinks, get2shortlinks, mdisk, arolink:
//
//	GET {base_url}/api?api={api_key}&url={encoded_url}
func callAPI(longURL string) (string, error) {
	base := strings.TrimRight(config.ShortenerURL, "/")
	apiURL := fmt.Sprintf("%s/api?api=%s&url=%s",
		base,
		config.ShortenerAPI,
		url.QueryEscape(longURL),
	)

	resp, err := client.Get(apiURL)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}

	var r apiResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return "", fmt.Errorf("json parse: %w", err)
	}

	// Try all known response field names (different APIs use different names)
	for _, candidate := range []string{
		r.ShortenedURL, r.ShortLink, r.ShortURL,
		r.ShortenURL, r.Shortlink, r.Result, r.URL,
	} {
		if candidate != "" && candidate != longURL {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("no short URL in response (status=%s body=%s)", r.Status, string(body))
}

// ShortenAll shortens all URL buttons in a markup map slice concurrently.
// Used in sendFilter to shorten link buttons before sending.
func ShortenAll(buttons [][]map[string]string) [][]map[string]string {
	if config.ShortenerAPI == "" || config.ShortenerURL == "" {
		return buttons
	}

	result := make([][]map[string]string, len(buttons))
	for i, row := range buttons {
		result[i] = make([]map[string]string, len(row))
		for j, btn := range row {
			newBtn := make(map[string]string)
			for k, v := range btn {
				newBtn[k] = v
			}
			if u, ok := btn["Url"]; ok && u != "" {
				newBtn["Url"] = Shorten(u)
			}
			result[i][j] = newBtn
		}
	}
	return result
}
