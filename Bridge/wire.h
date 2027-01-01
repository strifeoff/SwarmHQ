#pragma once
#include <ctype.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
// Small bounded JSON reader: spans refer to the caller's immutable buffer.
typedef struct {
  const char *p, *end;
} J;
typedef struct {
  char *p;
  size_t n, cap;
} Buf;
static void add(Buf *b, const char *p, size_t n) {
  if (n > 32 * 1024 * 1024 - b->n)
    exit(70);
  if (b->n + n + 1 > b->cap) {
    b->cap = (b->n + n + 1) * 3 / 2 + 128;
    b->p = realloc(b->p, b->cap);
    if (!b->p)
      exit(70);
  }
  memcpy(b->p + b->n, p, n);
  b->n += n;
  b->p[b->n] = 0;
}
static void put(Buf *b, const char *p) { add(b, p, strlen(p)); }
static void drop(Buf *b) {
  free(b->p);
  *b = (Buf){0};
}
static void quote(Buf *b, const char *p) {
  put(b, "\"");
  for (; *p; p++) {
    if (*p == '"' || *p == '\\')
      put(b, "\\");
    if ((unsigned char)*p < 32) {
      char hex[8];
      snprintf(hex, sizeof hex, "\\u%04x", (unsigned char)*p);
      put(b, hex);
    } else
      add(b, p, 1);
  }
  put(b, "\"");
}
static const char *ws(const char *p) {
  while (*p && strchr(" \r\n\t", *p))
    p++;
  return p;
}
static const char *scan(const char *p, int d) {
  if (d > 48)
    return NULL;
  if (*p == '"') {
    while (*++p != '"') {
      if ((unsigned char)*p < 32)
        return NULL;
      if (*p == '\\') {
        p++;
        if (*p == 'u') {
          for (int i = 0; i < 4; i++)
            if (!isxdigit((unsigned char)*++p))
              return NULL;
        } else if (!*p || !strchr("\"\\/bfnrt", *p))
          return NULL;
      }
    }
    return p + 1;
  }
  if (*p == '{' || *p == '[') {
    char end = *p == '{' ? '}' : ']';
    p = ws(p + 1);
    if (*p == end)
      return p + 1;
    for (;;) {
      if (end == '}') {
        if (*p != '"' || !(p = scan(p, d + 1)) || *(p = ws(p)) != ':')
          return NULL;
        p = ws(p + 1);
      }
      p = scan(p, d + 1);
      if (!p)
        return NULL;
      p = ws(p);
      if (*p == end)
        return p + 1;
      if (*p != ',')
        return NULL;
      p = ws(p + 1);
    }
  }
  if (!strncmp(p, "null", 4) || !strncmp(p, "true", 4))
    return p + 4;
  if (!strncmp(p, "false", 5))
    return p + 5;
  if (*p == '-')
    p++;
  if (!isdigit((unsigned char)*p))
    return NULL;
  if (*p == '0')
    p++;
  else
    while (isdigit((unsigned char)*p))
      p++;
  if (*p == '.') {
    p++;
    if (!isdigit((unsigned char)*p))
      return NULL;
    while (isdigit((unsigned char)*p))
      p++;
  }
  if (*p == 'e' || *p == 'E') {
    p++;
    if (*p == '+' || *p == '-')
      p++;
    if (!isdigit((unsigned char)*p))
      return NULL;
    while (isdigit((unsigned char)*p))
      p++;
  }
  return p;
}
static J parse(const char *s) {
  if (!s)
    return (J){0};
  s = ws(s);
  const char *e = scan(s, 0);
  return e && !*ws(e) ? (J){s, e} : (J){0};
}
static char kind(J j) { return j.p ? *j.p : 0; }
static J get(J j, const char *k) {
  if (kind(j) == '{') {
    const char *p = ws(j.p + 1);
    while (*p != '}') {
      const char *e = scan(p, 0);
      bool match =
          (size_t)(e - p) == strlen(k) + 2 && !memcmp(p + 1, k, strlen(k));
      p = ws(ws(e) + 1);
      e = scan(p, 0);
      if (match)
        return (J){p, e};
      p = ws(e);
      if (*p == ',')
        p = ws(p + 1);
    }
  }
  return (J){0};
}
static J next(J a, J prev) {
  if (kind(a) != '[')
    return (J){0};
  const char *p = ws(prev.p ? prev.end : a.p + 1);
  if (*p == ',')
    p = ws(p + 1);
  return *p == ']' ? (J){0} : (J){p, scan(p, 0)};
}
#define EACH(x, a) for (J x = next(a, (J){0}); x.p; x = next(a, x))
static void raw(Buf *b, J j) {
  if (j.p)
    add(b, j.p, j.end - j.p);
  else
    put(b, "null");
}
// Credentials, model IDs and job handles must be printable and unambiguous.
static bool text(J j, char *out, size_t cap) {
  if (kind(j) != '"' || j.end - j.p < 3 || (size_t)(j.end - j.p) > cap + 1)
    return false;
  size_t n = 0;
  for (const char *p = j.p + 1; p < j.end - 1; p++) {
    if (*p == '\\') {
      if (p[1] != '/')
        return false;
      p++;
    }
    if ((unsigned char)*p < 32 || *p == 127)
      return false;
    out[n++] = *p;
  }
  out[n] = 0;
  return true;
}
static bool eq(J j, const char *s) {
  char t[512];
  return text(j, t, sizeof t) && !strcmp(s, t);
}
static bool make_request(J r, const char *model, Buf *b) {
  char id[260];
  snprintf(id, sizeof id, "Local/%s", model);
  J msgs = get(r, "messages");
  J tools = get(r, "tools");
  if (!eq(get(r, "model"), id) || !next(msgs, (J){0}).p ||
      (tools.p && kind(tools) != '['))
    return false;
  EACH(t, tools) {
    if (!eq(get(t, "type"), "function") ||
        kind(get(get(t, "function"), "name")) != '"')
      return false;
  }
  EACH(m, msgs) {
    J role = get(m, "role"), calls = get(m, "tool_calls");
    bool calling = eq(role, "assistant") && next(calls, (J){0}).p;
    int content = kind(get(m, "content"));
    if (!(eq(role, "user") || eq(role, "assistant") || eq(role, "system") ||
          eq(role, "developer") || eq(role, "tool")) ||
        (content != '"' && !(calling && (!content || content == 'n'))) ||
        (calls.p && !calling) ||
        (eq(role, "tool") && kind(get(m, "tool_call_id")) != '"'))
      return false;
  }
  put(b, "{\"stream\":true,\"model\":");
  quote(b, model);
  put(b, ",\"messages\":[");
  bool comma = false;
  EACH(m, msgs) {
    if (comma)
      put(b, ",");
    comma = true;
    put(b, "{\"role\":");
    raw(b, get(m, "role"));
    put(b, ",\"content\":");
    raw(b, get(m, "content"));
    if (get(m, "tool_calls").p) {
      put(b, ",\"tool_calls\":");
      raw(b, get(m, "tool_calls"));
    }
    if (eq(get(m, "role"), "tool")) {
      put(b, ",\"tool_call_id\":");
      raw(b, get(m, "tool_call_id"));
    }
    put(b, "}");
  }
  put(b, "]");
  if (next(tools, (J){0}).p) {
    put(b, ",\"tools\":");
    raw(b, tools);
  }
  const char *params[] = {"temperature", "top_p", "max_tokens",
                          "max_completion_tokens"};
  for (int i = 0; i < 4; i++) {
    J v = get(r, params[i]);
    if (v.p && (*v.p == '-' || isdigit((unsigned char)*v.p))) {
      put(b, ",");
      quote(b, params[i]);
      put(b, ":");
      raw(b, v);
    }
  }
  put(b, "}");
  return true;
}
