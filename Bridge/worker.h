#pragma once
#include "net.h"
static SRWLOCK lock = SRWLOCK_INIT;
static char running[65];
static volatile LONG completed, failed;
static bool quiet;
// Last transition only; no request, profile or credential data.
static wchar_t state_path[1100];
static void report_state(const char *state, int code) {
  static const char *last;
  static int previous;
  if (!quiet || (last == state && previous == code))
    return;
  HANDLE h = CreateFileW(state_path, GENERIC_WRITE, FILE_SHARE_READ, NULL,
                         CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, NULL);
  if (h == INVALID_HANDLE_VALUE)
    return;
  char buf[128];
  DWORD written;
  int n = snprintf(buf, sizeof buf, "pid=%lu state=%s gateway=%d\r\n",
                   (unsigned long)GetCurrentProcessId(), state, code);
  if (WriteFile(h, buf, n, &written, NULL) && written == (DWORD)n) {
    last = state;
    previous = code;
  }
  CloseHandle(h);
}
static bool stopping(void) {
  return WaitForSingleObject(quit, 0) == WAIT_OBJECT_0;
}
static BOOL WINAPI stop(DWORD why) {
  (void)why;
  SetEvent(quit);
  return TRUE;
}
typedef struct {
  char path[128];
  int seq, count;
  Buf line, events;
  ULONGLONG last;
  bool final, got, broken;
} Stream;
static bool flush_packet(Stream *s, bool done, const char *error) {
  char tmp[80];
  Buf b = {0};
  snprintf(tmp, sizeof tmp, "{\"seq\":%d,\"events\":[", s->seq++);
  put(&b, tmp);
  if (s->count)
    put(&b, s->events.p);
  put(&b, "]");
  if (done)
    put(&b, ",\"done\":true");
  if (error) {
    put(&b, ",\"error\":");
    quote(&b, error);
  }
  put(&b, "}");
  int code = 0;
  for (int i = 0;
       i < 4 && !stopping() && !InterlockedCompareExchange(&aborted, 0, 0);
       i++) {
    code = rpc(s->path, b.p, NULL);
    if (code == 204 || (code >= 400 && code < 500 && code != 429))
      break;
    WaitForSingleObject(quit, 200u << i);
  }
  drop(&b);
  drop(&s->events);
  s->count = 0;
  s->last = GetTickCount64();
  if (code != 204)
    s->broken = true;
  return code == 204;
}
static bool line(Stream *s, const char *p) {
  p = ws(p);
  if (!*p || *p == ':' || !strncmp(p, "event:", 6))
    return true;
  if (!strncmp(p, "data:", 5))
    p = ws(p + 5);
  if (!strcmp(p, "[DONE]")) {
    s->final = true;
    return true;
  }
  J j = parse(p);
  if (!j.p || kind(get(j, "error")) == '{')
    return false;
  J c = next(get(j, "choices"), (J){0});
  J delta = get(c, "delta");
  if (!delta.p)
    delta = get(c, "message");
  J t = get(delta, "content"), reason = get(c, "finish_reason");
  if (kind(t) == '"' && t.end - t.p > 2) {
    s->got = true;
    if (s->count++)
      put(&s->events, ",");
    put(&s->events, "{\"Kind\":0,\"Text\":");
    raw(&s->events, t);
    put(&s->events, "}");
  }
  EACH(call, get(delta, "tool_calls")) {
    J index = get(call, "index"), fn = get(call, "function");
    if (kind(fn) != '{' || (index.p && !isdigit((unsigned char)*index.p)))
      return false;
    if (s->count++)
      put(&s->events, ",");
    put(&s->events, "{\"Kind\":1,\"Index\":");
    if (index.p)
      raw(&s->events, index);
    else
      put(&s->events, "0");
    J fields[] = {get(call, "id"), get(fn, "name"), get(fn, "arguments")};
    const char *keys[] = {",\"ID\":", ",\"Name\":", ",\"Arguments\":"};
    for (int i = 0; i < 3; i++) {
      if (kind(fields[i]) == '"') {
        put(&s->events, keys[i]);
        raw(&s->events, fields[i]);
        s->got = true;
      }
    }
    put(&s->events, "}");
  }
  if (kind(reason) == '"') {
    if (s->count++)
      put(&s->events, ",");
    put(&s->events, "{\"Kind\":2,\"FinishReason\":");
    raw(&s->events, reason);
    put(&s->events, "}");
    s->final = true;
  }
  if (s->count && (s->seq == 0 || s->count >= 60 || s->events.n > 32768 ||
                   GetTickCount64() - s->last >= 80))
    return flush_packet(s, false, NULL);
  return true;
}
static bool consume(void *state, const char *p, size_t n) {
  Stream *s = state;
  if (stopping() || InterlockedCompareExchange(&aborted, 0, 0))
    return false;
  while (n) {
    const char *nl = memchr(p, '\n', n);
    size_t k = nl ? (size_t)(nl - p) : n;
    if (s->line.n + k > 2u << 20)
      return false;
    add(&s->line, p, k);
    if (!nl)
      break;
    while (s->line.n && s->line.p[s->line.n - 1] == '\r')
      s->line.p[--s->line.n] = 0;
    if (!line(s, s->line.p))
      return false;
    s->line.n = 0;
    p += k + 1;
    n -= k + 1;
  }
  return true;
}
static bool job(J work, const char *id) {
  Stream s = {0};
  snprintf(s.path, sizeof s.path, "/api/node/result/%s", id);
  Buf body = {0};
  bool ok = make_request(get(work, "request"), cfg.model, &body);
  if (ok) {
    ok = request(false, "/v1/chat/completions", body.p, NULL, consume, &s) ==
         200;
    if (ok && s.line.n)
      ok = line(&s, s.line.p);
    ok = ok && s.got && s.final;
  }
  drop(&body);
  drop(&s.line);
  if (!s.broken)
    ok = flush_packet(
             &s, true,
             ok ? NULL
                : "Local model unavailable or unsupported text request") &&
         ok;
  else
    ok = false;
  drop(&s.events);
  return ok;
}
static unsigned __stdcall poll_jobs(void *unused) {
  (void)unused;
  HANDLE events[] = {quit, ready};
  char previous[65] = "";
  while (WaitForMultipleObjects(2, events, FALSE, INFINITE) ==
         WAIT_OBJECT_0 + 1) {
    Buf b = {0};
    int code = rpc("/api/node/next", NULL, &b);
    J w = parse(b.p);
    char id[65];
    if (code == 200 && text(get(w, "id"), id, sizeof id) &&
        isalnum((unsigned char)id[0]) &&
        strspn(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456"
                   "789-_.") == strlen(id) &&
        strcmp(id, previous) && !stopping()) {
      strcpy(previous, id);
      AcquireSRWLockExclusive(&lock);
      strcpy(running, id);
      InterlockedExchange(&aborted, 0);
      ReleaseSRWLockExclusive(&lock);
      bool ok = job(w, id);
      InterlockedIncrement(ok ? &completed : &failed);
      AcquireSRWLockExclusive(&lock);
      running[0] = 0;
      ReleaseSRWLockExclusive(&lock);
    } else if (code != 204)
      WaitForSingleObject(quit, 1500);
    drop(&b);
  }
  return 0;
}
static int heartbeat(bool online, const char *id) {
  Buf b = {0}, out = {0};
  put(&b, "{\"session\":");
  quote(&b, session);
  put(&b, ",\"running\":[");
  if (*id)
    quote(&b, id);
  put(&b, "],\"node\":{\"protocol\":1,\"limit\":1,\"name\":");
  quote(&b, cfg.name);
  if (online) {
    char ref[260];
    snprintf(ref, sizeof ref, "Local/%s", cfg.model);
    put(&b, ",\"models\":[{\"tools\":true,\"id\":");
    quote(&b, ref);
    put(&b, "}]");
  } else
    put(&b, ",\"paused\":true,\"models\":[]");
  put(&b, "}}");
  int code = rpc("/api/node/heartbeat", b.p, &out);
  J ack = parse(out.p);
  if (code == 200 && kind(get(ack, "id")) != '"')
    code = 0;
  AcquireSRWLockShared(&lock);
  bool cancel = code == 401 || code == 403;
  J list = get(ack, "cancel");
  EACH(x, list) {
    if (eq(x, running))
      cancel = true;
  }
  if (cancel)
    InterlockedExchange(&aborted, 1);
  ReleaseSRWLockShared(&lock);
  drop(&b);
  drop(&out);
  return code;
}
static int run_worker(void) {
#ifdef BRIDGE_TEST
  HANDLE single = CreateMutexW(NULL, FALSE, L"Local\\SwarmHQ.Bridge.Test");
#else
  HANDLE single =
      CreateMutexW(NULL, FALSE, L"Global\\SwarmHQ.Bridge.Worker.v1");
#endif
  if (!single || GetLastError() == ERROR_ALREADY_EXISTS) {
    puts("Bridge is already running or unavailable");
    return 2;
  }
  unsigned char random[16];
  if (BCryptGenRandom(NULL, random, sizeof random,
                      BCRYPT_USE_SYSTEM_PREFERRED_RNG))
    return 3;
  for (int i = 0; i < 16; i++)
    sprintf(session + i * 2, "%02x", random[i]);
  quit = CreateEventW(NULL, TRUE, FALSE, NULL);
  ready = CreateEventW(NULL, TRUE, FALSE, NULL);
  if (!quit || !ready)
    return 3;
  SetConsoleCtrlHandler(stop, TRUE);
  HANDLE t = (HANDLE)_beginthreadex(NULL, 0, poll_jobs, NULL, 0, NULL);
  if (!t)
    return 3;
  if (!quiet)
    printf("\nBRIDGE  |  %s  |  %s\nCtrl+C to stop\n", cfg.name, cfg.model);
  DWORD retry = 500;
  while (!stopping()) {
    char id[65];
    AcquireSRWLockShared(&lock);
    strcpy(id, running);
    ReleaseSRWLockShared(&lock);
    bool online = *id != 0;
    if (!online) {
      char ids[128][241];
      int n = models(ids, 128);
      for (int i = 0; i < n; i++)
        if (!strcmp(ids[i], cfg.model))
          online = true;
    }
    ULONGLONG now = GetTickCount64();
    int code = heartbeat(online, id);
    if (code == 200 && online)
      SetEvent(ready);
    else
      ResetEvent(ready);
    if (!quiet) {
      printf("\rGateway %3d | %4llu ms | %-14s | OK %ld | Failed %ld    ", code,
             (unsigned long long)(GetTickCount64() - now),
             *id      ? "Generating"
             : online ? "Model present"
                      : "Waiting model",
             InterlockedCompareExchange(&completed, 0, 0),
             InterlockedCompareExchange(&failed, 0, 0));
      fflush(stdout);
    }
    report_state(code != 200 ? "waiting-gateway" :
                 online ? "ready" : "waiting-model", code);
    // Healthy service keeps its normal heartbeat. Probe fast on recovery,
    // then back off when a dependency stays offline.
    bool healthy = code == 200 && online;
    if (healthy)
      retry = 500;
    WaitForSingleObject(quit, healthy ? 4000 : retry);
    DWORD cap = code == 200 ? 4000 : 10000;
    if (!healthy)
      retry = retry * 2 < cap ? retry * 2 : cap;
  }
  InterlockedExchange(&aborted, 1);
  rpc("/api/node/leave", "{}", NULL);
  if (WaitForSingleObject(t, 3000) != WAIT_OBJECT_0)
    ExitProcess(0);
  CloseHandle(t);
  CloseHandle(single);
  return 0;
}
