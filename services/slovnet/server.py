"""Private, stateless recognition and local grammatical inflection."""

import json
import os
import re
from http.server import BaseHTTPRequestHandler, HTTPServer

KINDS = {"PER": "PERSON", "LOC": "LOCATION", "ORG": "ORG"}
MAX_BODY = 2 << 20
MAX_FIELDS = 512
MAX_INPUT = 256 << 10
MAX_OUTPUT = 4 << 20
MAX_ITEMS = 128
MAX_TEXT_BYTES = 512
CASES = {"NOM": "nomn", "GEN": "gent", "DAT": "datv",
         "ACC": "accs", "INS": "ablt", "PRE": "loct"}


def parse_items(data):
    body = json.loads(data.decode("utf-8"))
    if not isinstance(body, dict) or set(body) != {"items"}:
        raise ValueError
    items = body["items"]
    if not isinstance(items, list) or not 0 < len(items) <= MAX_ITEMS:
        raise ValueError
    for item in items:
        if (not isinstance(item, dict) or set(item) != {"text", "kind", "case"}
                or not all(isinstance(v, str) for v in item.values())
                or item["kind"] not in ("PERSON", "LOCATION")
                or item["case"] not in CASES
                or not 0 < len(item["text"].encode()) <= MAX_TEXT_BYTES):
            raise ValueError
    return items


def compatible(a, b):
    # A surname can be shared by both genders or be a homonym in another case.
    genders = ("masc", "femn")
    return (a.case == b.case and a.number == b.number
            and (a.gender == b.gender or a.gender not in genders or b.gender not in genders))


def match_capitals(source, form):
    parts = source.split("-")
    if len(parts) != len(form.split("-")):
        return None
    result = []
    for old, new in zip(parts, form.split("-")):
        if old.isupper():
            result.append(new.upper())
        elif old.istitle():
            result.append(new.capitalize())
        elif old.islower():
            result.append(new)
        else:
            return None
    return "-".join(result)


def inflect(morph, text, kind, case):
    """Only apply an unambiguous dictionary form. Keep the whole phrase on doubt."""
    words = text.split(" ")
    if len(words) > 2 or any(not re.fullmatch(r"[А-Яа-яЁё]+(?:-[А-Яа-яЁё]+)*", w)
                             for w in words):
        return text
    parses = []
    for i, word in enumerate(words):
        if kind == "PERSON":
            tag = "Name" if i == 0 else "Surn"
        else:
            tag = "Geox" if i == len(words) - 1 else "ADJF"
        parses.append([p for p in morph.parse(word) if p.is_known and tag in p.tag
                       and (kind != "PERSON" or "sing" in p.tag)])

    result = []
    for i, variants in enumerate(parses):
        forms = set()
        for parse in variants:
            if len(words) == 2 and not any(compatible(parse.tag, q.tag) for q in parses[1-i]):
                continue
            request = {CASES[case]}
            if parse.tag.number:
                request.add(parse.tag.number)
            if parse.tag.gender in ("masc", "femn", "neut"):
                request.add(parse.tag.gender)
            if case == "ACC" and parse.tag.POS == "ADJF":
                request.add("inan")
            form = parse.inflect(request)
            if form is None:
                return text
            forms.add(match_capitals(words[i], form.word))
        if len(forms) != 1 or None in forms:
            return text
        result.append(forms.pop())
    return " ".join(result)


def parse_texts(data):
    body = json.loads(data.decode("utf-8"))
    if not isinstance(body, dict) or set(body) != {"texts"}:
        raise ValueError
    texts = body["texts"]
    if not isinstance(texts, list) or not 0 < len(texts) <= MAX_FIELDS:
        raise ValueError
    if not all(isinstance(text, str) for text in texts):
        raise ValueError
    if sum(len(text.encode()) for text in texts) > MAX_INPUT:
        raise ValueError
    return texts


def entities(model, texts):
    results = [[] for _ in texts]
    indices = [i for i, text in enumerate(texts) if text.strip()]
    if not indices:
        return results
    markups = model.map([texts[i] for i in indices])
    for i, markup in zip(indices, markups, strict=True):
        if markup.text != texts[i]:
            raise ValueError("mismatched markup")
        # Slovnet indexes code points; Go slices strings by UTF-8 byte offset.
        cursor = offset = 0
        for span in markup.spans:
            if not cursor <= span.start < span.stop <= len(markup.text):
                raise ValueError("invalid span")
            start = offset + len(markup.text[cursor:span.start].encode())
            cursor = span.stop
            offset = start + len(markup.text[span.start:cursor].encode())
            results[i].append({"start": start, "end": offset, "kind": KINDS[span.type]})
    return results


class InferenceServer(HTTPServer):
    # Queue short connection bursts while the single model handles a batch.
    # The default listen backlog of 5 can drop clients before do_POST runs.
    request_queue_size = 64


class Handler(BaseHTTPRequestHandler):
    timeout = 5

    def log_message(self, *args):
        # Even invalid request lines can contain user data.
        pass

    def reply(self, status, data=b"{}"):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.reply(200 if self.path == "/health" else 404)

    def do_POST(self):
        if self.path not in ("/recognize", "/inflect"):
            return self.reply(404)
        if self.headers.get_content_type() != "application/json":
            return self.reply(415)
        try:
            if "Transfer-Encoding" in self.headers:
                return self.reply(400)
            length, = self.headers.get_all("Content-Length", [])
            size = int(length)
            if not 0 < size <= MAX_BODY:
                return self.reply(413)
            data = self.rfile.read(size)
            if len(data) != size:
                return self.reply(400)
            if self.path == "/inflect":
                items = parse_items(data)
            else:
                texts = parse_texts(data)
        except (ValueError, RecursionError):
            return self.reply(400)
        try:
            if self.path == "/inflect":
                result = {"forms": [inflect(self.server.morph, **item) for item in items]}
            else:
                result = {"entities": entities(self.server.model, texts)}
            payload = json.dumps(result, separators=(",", ":")).encode()
        except Exception:
            # Model exceptions may quote the source text. Reject the entire batch.
            return self.reply(503)
        if len(payload) > MAX_OUTPUT:
            return self.reply(413)
        self.reply(200, payload)


if __name__ == "__main__":
    from navec import Navec
    from pymorphy3 import MorphAnalyzer
    from slovnet import NER

    ner = NER.load("slov.tar")
    ner.navec(Navec.load("nav.tar"))
    address = (os.environ.get("SLOVNET_BIND", "127.0.0.1"), 8091)
    # Serialize inference to bound memory and CPU, even with concurrent clients.
    with InferenceServer(address, Handler) as server:
        server.model = ner
        server.morph = MorphAnalyzer()
        server.serve_forever()
