"""Local Telegram -> Agentum Operator example. Python 3.10+ standard library."""
import json
import os
import time
import urllib.request
from getpass import getpass
from urllib.parse import urlsplit


def make_task(message):
    """Edit this function to implement your routing logic. Return None to skip."""
    text = message.get("text", "").strip()
    if text.startswith("/report "):
        return "Составь короткий отчёт, выдели риски и следующие шаги.\n" + text[8:]
    if text.startswith("/task "):
        return text[6:].strip()
    return None


def post(url, data, headers=None, local=False):
    request = urllib.request.Request(
        url, json.dumps(data).encode(), {"Content-Type": "application/json", **(headers or {})}
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({})) if local else urllib.request.build_opener()
    with opener.open(request, timeout=40) as response:
        raw = response.read()
        return json.loads(raw) if raw else {}


class Operator:
    def __init__(self, link):
        self.url = link["url"]
        parts = urlsplit(self.url)
        if parts.scheme != "http" or parts.hostname not in ("127.0.0.1", "localhost", "::1") or parts.path != "/mcp":
            raise ValueError("Ожидается локальный адрес Agentum")
        self.headers = {"Authorization": "Bearer " + link["token"], "Accept": "application/json, text/event-stream"}
        self.serial = 0
        hello = self.rpc("initialize", {"protocolVersion": "2025-03-26", "capabilities": {},
                                        "clientInfo": {"name": "agentum-telegram", "version": "1.0"}})
        self.headers["MCP-Protocol-Version"] = hello["protocolVersion"]
        self.rpc("notifications/initialized", {}, notify=True)

    def rpc(self, method, params, notify=False):
        body = {"jsonrpc": "2.0", "method": method, "params": params}
        if not notify:
            self.serial += 1
            body["id"] = self.serial
        response = post(self.url, body, self.headers, local=True)
        if not notify:
            return response["result"]

    def call(self, action, **args):
        result = self.rpc("tools/call", {"name": "operator_" + action, "arguments": args})
        if result.get("isError"):
            raise ValueError("Проверьте статус задачи и подключение")
        return json.loads(result["content"][0]["text"])


HELP = "/task текст — новая задача\n/report текст — отчёт\n/answer ответ — уточнить\n/status — проверить\n/cancel — остановить"


def authorized(message, owner):
    return (message.get("chat", {}).get("type") == "private"
            and message["chat"].get("id") == owner and message.get("from", {}).get("id") == owner
            and not message["from"].get("is_bot") and "forward_origin" not in message)


def describe(job):
    state = job["state"]
    if state == "waiting_input":
        return job["question"] + "\n" + "\n".join(job.get("options") or []) + "\nОтветьте через /answer текст"
    if state == "completed":
        return job["report"] or "Готово"
    if state == "running":
        return "Оператор работает…"
    if state == "cancelled":
        return "Отменено"
    return f"Требуется внимание в Agentum ({state}). " + (job.get("report") or job.get("reason") or "")


def main():
    owner = int(os.getenv("TELEGRAM_USER_ID") or input("Ваш числовой Telegram ID: "))
    if owner <= 0:
        raise ValueError("Укажите личный ID")
    token = os.getenv("TELEGRAM_BOT_TOKEN") or getpass("Токен Telegram-бота: ")
    operator = Operator(json.loads(getpass("Строка подключения из Agentum: ")))

    def telegram(method, **args):
        return post("https://api.telegram.org/bot" + token + "/" + method, args)["result"]

    def send(text):
        for i in range(0, len(text), 1900):
            telegram("sendMessage", chat_id=owner, text=text[i:i+1900])

    job, last, offset = None, "", 0
    started = time.time()
    print("Оператор подключён. Напишите боту /task и текст задачи. Для выхода нажмите Ctrl+C.")
    while True:
        try:
            polling = job and job["state"] == "running"
            updates = telegram("getUpdates", offset=offset, allowed_updates=["message"], timeout=3 if polling else 20)
            for update in updates:
                offset = update["update_id"] + 1
                msg = update.get("message", {})
                if not authorized(msg, owner) or msg.get("date", 0) < int(started):
                    continue
                text = msg.get("text", "").strip()
                task = make_task(msg)
                if job and text == "/cancel":
                    job = operator.call("cancel", id=job["id"])
                elif job and text.startswith("/answer "):
                    job = operator.call("answer", id=job["id"], answer=text[8:])
                elif job and text == "/status":
                    job = operator.call("status", id=job["id"])
                elif task:
                    if job and job["state"] in ("running", "waiting_input"):
                        send("Текущая задача ещё не завершена. Используйте /status или /cancel.")
                        continue
                    job = operator.call("submit", task=task)
                else:
                    send(HELP)
                    continue
                last = ""
            if job:
                if job["state"] == "running":
                    job = operator.call("status", id=job["id"])
                if last != job["state"]:
                    send(describe(job))
                    last = job["state"]
        except (OSError, KeyError, ValueError):
            # Never log a bot URL, credentials, or the user's task.
            print("Ошибка запроса. Проверьте соединение и ключи. Для нового ключа перезапустите бота.")
            time.sleep(4)


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        pass
    except (OSError, KeyError, ValueError, TypeError):
        raise SystemExit("Не удалось подключиться. Проверьте ID и ключи.")
