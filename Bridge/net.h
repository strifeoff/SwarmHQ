#pragma once
#ifndef _WIN32_WINNT
#define _WIN32_WINNT 0x0A00
#endif
#include "wire.h"
#include <windows.h>

#include <bcrypt.h>
#include <process.h>
#include <wincrypt.h>
#include <winhttp.h>
typedef struct {
  char gateway[320], name[97], model[241], key[161], local[320], token[512];
} Config;
static Config cfg;
static char session[33];
static HINTERNET http;
static HANDLE quit, ready;
static volatile LONG aborted;
static bool wide(const char *s, wchar_t *w, int cap) {
  return MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, s, -1, w, cap) > 0;
}
static bool endpoint(const char *base, bool remote, wchar_t *host,
                     INTERNET_PORT *port, bool *secure) {
  wchar_t url[512];
  URL_COMPONENTS u = {.dwStructSize = sizeof u,
                      .dwHostNameLength = 256,
                      .lpszHostName = host,
                      .dwUrlPathLength = (DWORD)-1};
  if (!wide(base, url, 512) || strpbrk(base, "@?#\\\r\n\t ") ||
      !WinHttpCrackUrl(url, 0, 0, &u) || !u.dwHostNameLength || !u.nPort)
    return false;
  *secure = u.nScheme == INTERNET_SCHEME_HTTPS;
  *port = u.nPort;
  if (remote)
#ifdef BRIDGE_TEST
    return !wcscmp(host, L"127.0.0.1") && !u.dwUrlPathLength;
#else
    return *secure && !u.dwUrlPathLength;
#endif
  return (*secure || u.nScheme == INTERNET_SCHEME_HTTP) &&
         u.dwUrlPathLength == 3 && !wcscmp(u.lpszUrlPath, L"/v1") &&
         (!wcscmp(host, L"127.0.0.1") || !wcsicmp(host, L"localhost"));
}
static bool validurl(const char *s, bool remote) {
  wchar_t h[256];
  INTERNET_PORT p;
  bool tls;
  return endpoint(s, remote, h, &p, &tls);
}
typedef bool (*Sink)(void *, const char *, size_t);
static int request(bool remote, const char *path, const char *body, Buf *out,
                   Sink sink, void *state) {
  wchar_t host[256], uri[512], auth[800];
  bool tls;
  INTERNET_PORT port;
  DWORD code = 0, size = sizeof code;
  const char *base = remote ? cfg.gateway : cfg.local;
  if (!endpoint(base, remote, host, &port, &tls) || !wide(path, uri, 512))
    return 0;
  HINTERNET c = WinHttpConnect(http, host, port, 0);
  if (!c)
    return 0;
  HINTERNET r = WinHttpOpenRequest(
      c, body ? L"POST" : L"GET", uri, NULL, WINHTTP_NO_REFERER,
      WINHTTP_DEFAULT_ACCEPT_TYPES, tls ? WINHTTP_FLAG_SECURE : 0);
  DWORD policy = WINHTTP_OPTION_REDIRECT_POLICY_NEVER;
  DWORD off = WINHTTP_DISABLE_COOKIES | WINHTTP_DISABLE_AUTHENTICATION;
  if (!r ||
      !WinHttpSetOption(r, WINHTTP_OPTION_REDIRECT_POLICY, &policy,
                        sizeof policy) ||
      !WinHttpSetOption(r, WINHTTP_OPTION_DISABLE_FEATURE, &off, sizeof off))
    goto end;
  WinHttpSetTimeouts(r, 4000, 4000, 8000,
                     sink                              ? 120000
                     : !strcmp(path, "/api/node/next") ? 29000
                     : remote                          ? 8000
                                                       : 2500);
  const char *key = remote ? cfg.key : cfg.token;
  char headers[760];
  snprintf(headers, sizeof headers,
           "Content-Type: application/json\r\n%s%s%s%s%s%s",
           *key ? "Authorization: Bearer " : "", key, *key ? "\r\n" : "",
           remote ? "X-Node-Session: " : "", remote ? session : "",
           remote ? "\r\n" : "");
  DWORD len = body ? (DWORD)strlen(body) : 0;
  if (!wide(headers, auth, 800) ||
      !WinHttpSendRequest(r, auth, -1L, (void *)body, len, len, 0) ||
      !WinHttpReceiveResponse(r, NULL) ||
      !WinHttpQueryHeaders(
          r, WINHTTP_QUERY_STATUS_CODE | WINHTTP_QUERY_FLAG_NUMBER, NULL, &code,
          &size, NULL))
    goto end;
  if (code == 200) {
    char chunk[8192];
    DWORD n;
    size_t total = 0;
    for (;;) {
      if (!WinHttpReadData(r, chunk, sizeof chunk, &n)) {
        code = 0;
        break;
      }
      if (!n)
        break;
      total += n;
      if (total > (sink ? 64u << 20 : (8u << 20) + 65536) ||
          memchr(chunk, 0, n)) {
        code = 0;
        break;
      }
      if (sink) {
        if (!sink(state, chunk, n)) {
          code = 0;
          break;
        }
      } else if (out)
        add(out, chunk, n);
    }
  }
end:
  if (r)
    WinHttpCloseHandle(r);
  WinHttpCloseHandle(c);
  return (int)code;
}
static int rpc(const char *path, const char *body, Buf *out) {
  return request(true, path, body, out, NULL, NULL);
}
static int models(char ids[][241], int max) {
  Buf b = {0};
  int n = 0;
  if (request(false, "/v1/models", NULL, &b, NULL, NULL) == 200) {
    J a = get(parse(b.p), "data");
    EACH(m, a) {
      if (n == max)
        break;
      if (text(get(m, "id"), ids[n], 241))
        n++;
    }
  }
  drop(&b);
  return n;
}
