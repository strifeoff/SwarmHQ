#include "wire.h"
#include <assert.h>
int main(void) {
  Buf out = {0};
  const char *r = "{\"model\":\"Local/"
                  "demo\",\"messages\":[{\"role\":\"user\",\"content\":"
                  "\"Привет \\n\\\"\"}],\"temperature\":0.4}";
  J j = parse(r);
  assert(make_request(j, "demo", &out));
  J result = parse(out.p);
  assert(eq(get(result, "model"), "demo"));
  assert(kind(get(result, "stream")) == 't');
  assert(!make_request(j, "private", &out));
  drop(&out);
  quote(&out, "a\"b\n");
  assert(parse(out.p).p);
  drop(&out);
  J turn = parse("{\"model\":\"Local/demo\",\"tools\":[{\"type\":\"function\","
                 "\"function\":{\"name\":\"ping\"}}],\"messages\":[{\"role\":\"assistant\","
                 "\"content\":null,\"tool_calls\":[{\"id\":\"x\",\"type\":\"function\","
                 "\"function\":{\"name\":\"ping\",\"arguments\":\"{}\"}}]},"
                 "{\"role\":\"tool\",\"tool_call_id\":\"x\",\"content\":\"ok\"}]}");
  assert(make_request(turn, "demo", &out));
  J body = parse(out.p), msgs = get(body, "messages");
  J first = next(msgs, (J){0});
  assert(next(get(body, "tools"), (J){0}).p);
  assert(next(get(first, "tool_calls"), (J){0}).p);
  assert(eq(get(next(msgs, first), "tool_call_id"), "x"));
  drop(&out);
  char copy[512];
  strcpy(copy, r);
  for (size_t i = 0; i < strlen(r); ++i) {
    copy[i] = 0;
    assert(!parse(copy).p);
    copy[i] = r[i];
  }
  assert(!parse("{\"incomplete\": [1,]}").p);
  puts("wire tests OK");
}
