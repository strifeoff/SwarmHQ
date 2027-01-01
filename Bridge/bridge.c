#include "worker.h"
#include <conio.h>
static wchar_t dir[1024], file[1100];
static bool config_io(bool save) {
  DATA_BLOB input = {sizeof cfg, (BYTE *)&cfg}, output = {0};
  BYTE data[8192];
  DWORD n = 0;
  bool ok = false;
  if (save) {
    if (!CryptProtectData(&input, L"Bridge v1", NULL, NULL, NULL,
                          CRYPTPROTECT_UI_FORBIDDEN, &output))
      return false;
    wchar_t tmp[1150];
    swprintf(tmp, 1150, L"%ls.tmp", file);
    HANDLE h = CreateFileW(tmp, GENERIC_WRITE, 0, NULL, CREATE_NEW,
                           FILE_ATTRIBUTE_NORMAL, NULL);
    if (h != INVALID_HANDLE_VALUE) {
      ok = WriteFile(h, output.pbData, output.cbData, &n, NULL) &&
           n == output.cbData;
      CloseHandle(h);
      ok =
          ok && MoveFileExW(tmp, file,
                            MOVEFILE_REPLACE_EXISTING | MOVEFILE_WRITE_THROUGH);
      if (!ok)
        DeleteFileW(tmp);
    }
  } else {
    HANDLE h = CreateFileW(file, GENERIC_READ, FILE_SHARE_READ, NULL,
                           OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, NULL);
    if (h == INVALID_HANDLE_VALUE)
      return false;
    ok = ReadFile(h, data, sizeof data, &n, NULL);
    CloseHandle(h);
    input = (DATA_BLOB){n, data};
    if (!ok || !CryptUnprotectData(&input, NULL, NULL, NULL, NULL,
                                   CRYPTPROTECT_UI_FORBIDDEN, &output))
      return false;
    ok = output.cbData == sizeof cfg;
    if (ok) {
      memcpy(&cfg, output.pbData, sizeof cfg);
      ok = !cfg.gateway[319] && !cfg.local[319] && !cfg.name[96] &&
           !cfg.model[240] && !cfg.token[511] && !cfg.key[160] &&
           validurl(cfg.gateway, true) && validurl(cfg.local, false);
    }
  }
  SecureZeroMemory(output.pbData, output.cbData);
  LocalFree(output.pbData);
  return ok;
}
static void ask(const char *label, char *p, size_t cap, bool secret) {
  printf("%s", label);
  fflush(stdout);
  HANDLE h = GetStdHandle(STD_INPUT_HANDLE);
  DWORD mode = 0;
  bool hide = secret && GetConsoleMode(h, &mode);
  if (hide && !SetConsoleMode(h, mode & ~ENABLE_ECHO_INPUT))
    exit(1);
  char buf[1024];
  char *res = fgets(buf, sizeof buf, stdin);
  if (hide) {
    SetConsoleMode(h, mode);
    puts("");
  }
  if (!res)
    exit(1);
  buf[strcspn(buf, "\r\n")] = 0;
  if (strlen(buf) >= cap || strpbrk(buf, "\033\t")) {
    puts("Invalid input");
    exit(1);
  }
  strcpy(p, buf);
  SecureZeroMemory(buf, sizeof buf);
}
static bool yes(const char *q) {
  char a[12];
  ask(q, a, sizeof a, false);
  return !stricmp(a, "y");
}
static bool choose_model(void) {
  char ids[128][241];
  int n = models(ids, 128);
  if (!n) {
    puts("No models. Check local URL and API key.");
    return false;
  }
  for (int i = 0; i < n; i++)
    printf(" [%d] %s\n", i + 1, ids[i]);
  char s[12];
  ask("Publish model number [1]: ", s, sizeof s, false);
  int i = *s ? atoi(s) : 1;
  if (i < 1 || i > n)
    return false;
  strcpy(cfg.model, ids[i - 1]);
  return true;
}
static bool endpoint_menu(void) {
  ask("Local API [auto: 8080,1234,11434,8000 /v1]: ", cfg.local,
      sizeof cfg.local, false);
  if (!cfg.local[0]) {
    int ports[] = {8080, 1234, 11434, 8000};
    char id[1][241];
    for (int i = 0; i < 4; i++) {
      snprintf(cfg.local, sizeof cfg.local, "http://127.0.0.1:%d/v1", ports[i]);
      if (models(id, 1))
        break;
    }
    printf("Endpoint: %s\n", cfg.local);
  }
  if (!validurl(cfg.local, false)) {
    puts("Use http://127.0.0.1:PORT/v1");
    return false;
  }
  ask("Local API key (optional): ", cfg.token, sizeof cfg.token, true);
  return choose_model();
}
static bool setup(void) {
  bool old = config_io(false);
  if (old && !yes("Replace current configuration? [y/N] "))
    return false;
  if (old && yes("Keep existing Gateway identity? [y/N] ")) {
    ZeroMemory(cfg.token, sizeof cfg.token);
    return endpoint_menu() && config_io(true);
  }
  ZeroMemory(&cfg, sizeof cfg);
  if (!endpoint_menu())
    return false;
  ask("Gateway origin (https://host[:port]): ", cfg.gateway, sizeof cfg.gateway,
      false);
  size_t l = strlen(cfg.gateway);
  if (l && cfg.gateway[l - 1] == '/')
    cfg.gateway[l - 1] = 0;
  if (!validurl(cfg.gateway, true))
    return false;
  ask("Device name: ", cfg.name, sizeof cfg.name, false);
  if (!*cfg.name)
    return false;
  printf("Share %s with %s as %s\n", cfg.model, cfg.gateway, cfg.name);
  if (!yes("Confirm [y/N]: "))
    return false;
  char secret[161];
  ask("AGTM invitation or ag_node_ key: ", secret, sizeof secret, true);
  Buf out = {0};
  int code;
  if (!strncmp(secret, "AGTM-", 5)) {
    Buf b = {0};
    put(&b, "{\"mode\":\"node\",\"name\":");
    quote(&b, cfg.name);
    put(&b, ",\"code\":");
    quote(&b, secret);
    put(&b, "}");
    code = rpc("/api/node/pair/join", b.p, &out);
    drop(&b);
    if (code == 200 &&
        !text(get(parse(out.p), "node"), cfg.key, sizeof cfg.key))
      code = 0;
  } else if (!strncmp(secret, "ag_node_", 8)) {
    strcpy(cfg.key, secret);
    code = rpc("/api/node/check", NULL, &out);
    if (code == 200 && kind(get(parse(out.p), "id")) != '"')
      code = 0;
  } else
    return false;
  SecureZeroMemory(secret, sizeof secret);
  drop(&out);
  if (code != 200 || strncmp(cfg.key, "ag_node_", 8) || strlen(cfg.key) < 32) {
    printf("Gateway rejected registration (%d)\n", code);
    return false;
  }
  if (!config_io(true)) {
    puts("Save failed. Revoke the device on Gateway.");
    return false;
  }
  return true;
}
// Static scripts only. No configuration or secrets are interpolated into
// commands.
static int task(bool install, bool logon) {
  wchar_t ps[512], cmd[4096];
  if (!GetSystemDirectoryW(ps, 400))
    return 1;
  wcscat(ps, L"\\WindowsPowerShell\\v1.0\\powershell.exe");
  const wchar_t *prefix =
      L"powershell.exe -NoProfile -NonInteractive -Command "
      L"\"$ErrorActionPreference='Stop';$n='SwarmHQ-Bridge-v1';$p=Join-Path "
      L"$env:LOCALAPPDATA 'SwarmHQ-Bridge\\Bridge.exe';$t=Get-ScheduledTask "
      L"-TaskName $n -TaskPath '\\' -ea 0;";
  const wchar_t *create =
      L"if($t){throw 'Already "
      L"installed'};$u=[Security.Principal.WindowsIdentity]::GetCurrent().Name;"
      L"$a=New-ScheduledTaskAction -Execute $p -Argument "
      L"'headless';$s=New-ScheduledTaskSettingsSet -ExecutionTimeLimit "
      L"([timespan]::Zero) -AllowStartIfOnBatteries "
      L"-DontStopIfGoingOnBatteries -StartWhenAvailable -RestartCount 10 "
      L"-RestartInterval (New-TimeSpan -Minutes 1) -MultipleInstances IgnoreNew;"
      L"if($login){$tr=New-ScheduledTaskTrigger -AtLogOn -User $u;"
      L"$lt='Interactive'}else{$tr=New-ScheduledTaskTrigger -AtStartup;$lt='S4U'};"
      L"$i=New-ScheduledTaskPrincipal -UserId $u "
      L"-LogonType $lt -RunLevel Limited;Register-ScheduledTask -TaskName $n "
      L"-Action $a -Trigger $tr -Settings $s "
      L"-Principal $i|Out-Null; Start-ScheduledTask -TaskName $n\"";
  const wchar_t *remove =
      L"if($t){if($t.Actions.Execute -ne $p){throw 'Different task "
      L"owner'};Stop-ScheduledTask -InputObject $t;Unregister-ScheduledTask "
      L"-InputObject $t -Confirm:$false}\"";
  swprintf(cmd, 4096, L"%ls%ls%ls", prefix,
           logon ? L"$login=$true;" : L"$login=$false;", install ? create : remove);
  STARTUPINFOW si = {.cb = sizeof si};
  PROCESS_INFORMATION pi = {0};
  if (!CreateProcessW(ps, cmd, NULL, NULL, FALSE, 0, NULL, NULL, &si, &pi))
    return 1;
  WaitForSingleObject(pi.hProcess, INFINITE);
  DWORD rc = 1;
  GetExitCodeProcess(pi.hProcess, &rc);
  CloseHandle(pi.hProcess);
  CloseHandle(pi.hThread);
  return rc ? 1 : 0;
}
static int manage(bool install, bool logon) {
  wchar_t src[2048], dst[1100];
  swprintf(dst, 1100, L"%ls\\Bridge.exe", dir);
  DWORD n = GetModuleFileNameW(NULL, src, 2048);
  if (!n || n >= 2048 || !wcsicmp(src, dst))
    return 1;
  if (install) {
    if (!config_io(false) || !CopyFileW(src, dst, TRUE))
      return 1;
    if (task(true, logon)) {
      DeleteFileW(dst);
      return 1;
    }
    return 0;
  }
  if (task(false, false))
    return 1;
  for (int i = 0; i < 20; i++) {
    if (DeleteFileW(dst) || GetLastError() == ERROR_FILE_NOT_FOUND)
      return 0;
    Sleep(200);
  }
  return 1;
}
static int action(const char *op) {
  if (!strcmp(op, "setup"))
    return !setup();
  if (!strcmp(op, "install"))
    return manage(true, false);
  if (!strcmp(op, "install-logon"))
    return manage(true, true);
  if (!strcmp(op, "uninstall"))
    return manage(false, false);
  if (!strcmp(op, "purge")) {
    if (!yes("Remove startup and local keys? Revoke node in Agentum "
             "separately. [y/N] ") ||
        manage(false, false))
      return 1;
    if (!DeleteFileW(file) && GetLastError() != ERROR_FILE_NOT_FOUND)
      return 1;
    DeleteFileW(state_path);
    return !RemoveDirectoryW(dir);
  }
  if (!strcmp(op, "probe")) {
    strcpy(cfg.local, "http://127.0.0.1:8080/v1");
    char ids[128][241];
    int n = models(ids, 128);
    printf("Visible models: %d\n", n);
    return !n;
  }
  if (!config_io(false)) {
    puts("No usable profile. Run setup under this Windows account.");
    return 1;
  }
  if (!strcmp(op, "status")) {
    printf("%s | %s | %s\n", cfg.name, cfg.local, cfg.model);
    char ids[128][241];
    printf("Models: %d | Gateway HTTP: %d\n", models(ids, 128),
           rpc("/api/node/check", NULL, NULL));
    return 0;
  }
  if (!strcmp(op, "run"))
    return run_worker();
  return 1;
}
int main(int argc, char **argv) {
  SetConsoleOutputCP(CP_UTF8);
  SetConsoleCP(CP_UTF8);
  quiet = argc > 1 && !strcmp(argv[1], "headless");
  // No boot sleep: retry only dependencies that are actually unavailable.
  DWORD retry = 250;
  for (;;) {
    DWORD n = GetEnvironmentVariableW(L"LOCALAPPDATA", dir, 980);
    if (!n || n >= 980)
      return 10; // environment cannot change inside this process
    wcscat(dir, L"\\SwarmHQ-Bridge");
    swprintf(file, 1100, L"%ls\\profile.dpapi", dir);
    swprintf(state_path, 1100, L"%ls\\worker.state", dir);
    if (!http)
      http = WinHttpOpen(L"Bridge/0.2", WINHTTP_ACCESS_TYPE_NO_PROXY, NULL, NULL, 0);
    if (!quiet) {
      if (!http)
        return 11;
      break;
    }
    if (http && config_io(false))
      return run_worker();
    SecureZeroMemory(&cfg, sizeof cfg);
    report_state(!http ? "waiting-winhttp" :
                 GetFileAttributesW(file) == INVALID_FILE_ATTRIBUTES ?
                 "waiting-profile" : "waiting-dpapi-or-invalid-profile", 0);
    Sleep(retry);
    retry = retry < 15000 ? retry * 2 : 30000;
  }
  if (argc > 1) {
    if (!strcmp(argv[1], "setup"))
      CreateDirectoryW(dir, NULL);
    int rc = action(argv[1]);
    if (rc)
      puts("Operation failed. Startup management requires administrator "
           "rights.");
    return rc;
  }
  for (;;) {
    printf("\n  B R I D G E    /    0.2    Windows x64\n  "
           "---------------------------------------\n");
    if (config_io(false))
      printf("  %s  |  %s\n  %s\n", cfg.name, cfg.local, cfg.model);
    else
      puts("  Not configured");
    puts("\n  1  Connect / configure    2  Run live\n  3  Check connection     "
         "  4  Install at system boot\n  5  Remove startup         6  Purge "
         "local data\n  0  Exit");
    char s[8];
    ask(" > ", s, sizeof s, false);
    if (!strcmp(s, "0"))
      break;
    if (strlen(s) != 1 || *s < '1' || *s > '6')
      continue;
    const char *ops[] = {"setup",   "run",       "status",
                         "install", "uninstall", "purge"};
    if (*s == '1')
      CreateDirectoryW(dir, NULL);
    int rc = action(ops[*s - '1']);
    puts(rc ? "Failed/cancelled. Startup changes require administrator rights."
            : "OK");
    if (*s == '2' && !rc)
      break;
  }
  return 0;
}
