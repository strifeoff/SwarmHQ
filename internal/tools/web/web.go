// Package web provides the internet tools of a role: web_search looks the web
// up without an API key (DuckDuckGo's HTML endpoint), and web_fetch reads one
// page and returns its text. Both tools report themselves as internet tools,
// so the data policy of a project checks them before they touch the network.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// defaultSearchURL is the DuckDuckGo HTML endpoint; the tests point it at a
// local server instead.
const defaultSearchURL = "https://html.duckduckgo.com/html/?q="

// userAgent is sent with every request: the search endpoint answers clients
// that do not pretend to be a browser with an empty page.
const userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36"

// maxBytes bounds one fetched page before the extraction.
const maxBytes = 4 << 20

// maxRunes bounds the text one fetched page returns to the model.
const maxRunes = 12000

// Search is the web_search tool.
type Search struct {
	client    *http.Client
	searchURL string
}

// NewSearch returns the search tool.
func NewSearch() *Search {
	return &Search{
		client:    &http.Client{Timeout: 20 * time.Second},
		searchURL: defaultSearchURL,
	}
}

// Name implements core.Tool.
func (s *Search) Name() string { return "web_search" }

// Description implements core.Tool.
func (s *Search) Description() string {
	return "Поиск в интернете (DuckDuckGo): возвращает заголовки, ссылки и фрагменты результатов по запросу. Не требует ключа."
}

// Parameters implements core.Tool.
func (s *Search) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{"type": "string", "description": "поисковый запрос"},
			"limit": map[string]any{"type": "integer", "description": "сколько результатов вернуть (1–10, по умолчанию 5)"},
		},
		"required": []string{"query"},
	}
}

// Internet reports that the tool reaches the internet, so a project data
// policy checks it before it runs.
func (s *Search) Internet() bool { return true }

// searchArgs is the argument object of web_search.
type searchArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

// Run implements core.Tool.
func (s *Search) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var req searchArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return "", fmt.Errorf("аргументы не разобраны: %w", err)
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return "", errors.New("пустой поисковый запрос")
	}
	if req.Limit <= 0 {
		req.Limit = 5
	}
	if req.Limit > 10 {
		req.Limit = 10
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.searchURL+url.QueryEscape(req.Query), nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept-Language", "ru-RU,ru;q=0.9,en;q=0.8")
	resp, err := s.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("поиск не удался: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("поиск не удался: сервер ответил %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", fmt.Errorf("поиск не удался: %w", err)
	}
	results := parseResults(string(body), req.Limit)
	if len(results) == 0 {
		return "ничего не найдено: попробуй другие слова в запросе", nil
	}
	var out strings.Builder
	for i, r := range results {
		fmt.Fprintf(&out, "%d. %s\n   %s\n", i+1, r.title, r.url)
		if r.snippet != "" {
			fmt.Fprintf(&out, "   %s\n", r.snippet)
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// result is one search hit.
type result struct {
	title   string
	url     string
	snippet string
}

var (
	resultLinkRe = regexp.MustCompile(`(?s)<a[^>]*class="result__a"[^>]*href="([^"]*)"[^>]*>(.*?)</a>`)
	resultSnipRe = regexp.MustCompile(`(?s)<a[^>]*class="result__snippet"[^>]*>(.*?)</a>`)
	tagsRe       = regexp.MustCompile(`<[^>]+>`)
	spacesRe     = regexp.MustCompile(`[ \t\r\f\v]+`)
	uddgRe       = regexp.MustCompile(`uddg=([^&]+)`)
)

// parseResults pulls the hits out of the DuckDuckGo HTML page: the links and
// the snippets come in the same order, so they pair by index.
func parseResults(page string, limit int) []result {
	links := resultLinkRe.FindAllStringSubmatch(page, -1)
	snippets := resultSnipRe.FindAllStringSubmatch(page, -1)
	out := make([]result, 0, limit)
	for i, m := range links {
		if len(out) >= limit {
			break
		}
		title := cleanText(m[2])
		if title == "" {
			continue
		}
		r := result{title: title, url: resolveLink(m[1])}
		if i < len(snippets) {
			r.snippet = cleanText(snippets[i][1])
		}
		out = append(out, r)
	}
	return out
}

// resolveLink turns the redirect link of DuckDuckGo into the real address.
func resolveLink(href string) string {
	href = strings.TrimSpace(html.UnescapeString(href))
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	if m := uddgRe.FindStringSubmatch(href); len(m) == 2 {
		if decoded, err := url.QueryUnescape(m[1]); err == nil {
			return decoded
		}
	}
	return href
}

// cleanText strips the markup of one fragment and collapses the whitespace.
func cleanText(s string) string {
	s = tagsRe.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = spacesRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// Fetch is the web_fetch tool.
type Fetch struct {
	client *http.Client
}

// NewFetch returns the page reader tool.
func NewFetch() *Fetch {
	return &Fetch{client: &http.Client{Timeout: 20 * time.Second}}
}

// Name implements core.Tool.
func (f *Fetch) Name() string { return "web_fetch" }

// Description implements core.Tool.
func (f *Fetch) Description() string {
	return "Загружает страницу по URL и возвращает её текст (обрезанный). Для html вынимает заголовок и основной текст."
}

// Parameters implements core.Tool.
func (f *Fetch) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url": map[string]any{"type": "string", "description": "адрес страницы (http или https)"},
		},
		"required": []string{"url"},
	}
}

// Internet reports that the tool reaches the internet, so a project data
// policy checks it before it runs.
func (f *Fetch) Internet() bool { return true }

// fetchArgs is the argument object of web_fetch.
type fetchArgs struct {
	URL string `json:"url"`
}

// Run implements core.Tool.
func (f *Fetch) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var req fetchArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return "", fmt.Errorf("аргументы не разобраны: %w", err)
	}
	req.URL = strings.TrimSpace(req.URL)
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("нужен адрес страницы http или https")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", userAgent)
	resp, err := f.client.Do(request)
	if err != nil {
		return "", fmt.Errorf("страница не загрузилась: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("страница не загрузилась: сервер ответил %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", fmt.Errorf("страница не загрузилась: %w", err)
	}
	contentType := resp.Header.Get("Content-Type")
	text := string(body)
	if strings.Contains(contentType, "html") || looksHTML(text) {
		text = extractText(text)
	} else {
		text = cleanText(text)
	}
	runes := []rune(text)
	if len(runes) > maxRunes {
		text = string(runes[:maxRunes]) + "\n… (обрезано)"
	}
	return "URL: " + req.URL + "\n\n" + text, nil
}

// titleRe finds the page title; the blockRe drops the script, style, and
// noscript bodies (RE2 has no backreferences, so each close tag is named).
var (
	titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	blockRe = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>|<style[^>]*>.*?</style>|<noscript[^>]*>.*?</noscript>`)
)

// looksHTML reports whether the body reads like an HTML page even when the
// server did not say so.
func looksHTML(text string) bool {
	head := text
	if len(head) > 512 {
		head = head[:512]
	}
	head = strings.ToLower(head)
	return strings.Contains(head, "<!doctype html") || strings.Contains(head, "<html")
}

// extractText pulls the title and the readable text out of an HTML page.
func extractText(page string) string {
	title := ""
	if m := titleRe.FindStringSubmatch(page); len(m) == 2 {
		title = cleanText(m[1])
	}
	page = blockRe.ReplaceAllString(page, " ")
	page = tagsRe.ReplaceAllString(page, " ")
	page = html.UnescapeString(page)
	page = spacesRe.ReplaceAllString(page, " ")
	page = strings.TrimSpace(page)
	if title != "" {
		return title + "\n\n" + page
	}
	return page
}
