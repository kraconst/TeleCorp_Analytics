import io
import json
import unittest
from contextlib import redirect_stderr
from http.client import HTTPConnection
from threading import Event, Thread
from types import SimpleNamespace
from unittest.mock import Mock

from pymorphy3 import MorphAnalyzer

from server import Handler, InferenceServer, MAX_FIELDS, MAX_INPUT


class ServiceTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.morph = MorphAnalyzer()

    def setUp(self):
        self.httpd = InferenceServer(("127.0.0.1", 0), Handler)
        self.httpd.model = Mock()
        self.httpd.morph = self.morph
        worker = Thread(target=self.httpd.serve_forever, args=(0.01,))
        worker.start()
        self.addCleanup(self.httpd.server_close)
        self.addCleanup(worker.join)
        self.addCleanup(self.httpd.shutdown)

    def test_clients_can_queue_while_model_is_busy(self):
        entered, release = Event(), Event()

        def recognize(texts):
            entered.set()
            release.wait(timeout=5)
            return [SimpleNamespace(text=text, spans=[]) for text in texts]

        self.httpd.model.map.side_effect = recognize
        clients = []
        try:
            for i in range(33):
                conn = HTTPConnection(*self.httpd.server_address, timeout=2)
                self.addCleanup(conn.close)
                conn.request("POST", "/recognize", json.dumps({"texts": [str(i)]}),
                             {"Content-Type": "application/json"})
                clients.append(conn)
                if i == 0:
                    self.assertTrue(entered.wait(timeout=2))
        finally:
            release.set()
        for conn in clients:
            with conn.getresponse() as response:
                self.assertEqual(response.status, 200)
                self.assertEqual(json.load(response), {"entities": [[]]})

    def request(self, texts):
        return self.post("/recognize", {"texts": texts})

    def post(self, path, body):
        conn = HTTPConnection(*self.httpd.server_address, timeout=2)
        self.addCleanup(conn.close)
        conn.request("POST", path, json.dumps(body),
                     {"Content-Type": "application/json"})
        response = conn.getresponse()
        return response.status, json.load(response)

    def test_inflect_repeated_values_all_cases(self):
        cases = ("NOM", "GEN", "DAT", "ACC", "INS", "PRE")
        items = [{"text": text, "kind": kind, "case": case}
                 for text, kind in [("Ивана Петрова", "PERSON"), ("Москве", "LOCATION")]
                 for case in cases]
        self.assertEqual(self.post("/inflect", {"items": items}), (200, {"forms": [
            "Иван Петров", "Ивана Петрова", "Ивану Петрову", "Ивана Петрова",
            "Иваном Петровым", "Иване Петрове",
            "Москва", "Москвы", "Москве", "Москву", "Москвой", "Москве",
        ]}))
        self.httpd.model.map.assert_not_called()

    def test_inflect_gender_capitals_hyphens_and_fallback(self):
        examples = [
            ("Анна Котова", "PERSON", "INS", "Анной Котовой"),
            ("Ирина Шевченко", "PERSON", "DAT", "Ирине Шевченко"),
            ("ПАВЕЛ", "PERSON", "GEN", "ПАВЛА"),
            ("Санкт-Петербург", "LOCATION", "PRE", "Санкт-Петербурге"),
            ("Ростов-на-Дону", "LOCATION", "GEN", "Ростова-на-Дону"),
            ("Нижний Новгород", "LOCATION", "ACC", "Нижний Новгород"),
            ("Сочи", "LOCATION", "DAT", "Сочи"),
            ("Анне Котовой", "PERSON", "NOM", "Анне Котовой"),
            ("Иван Ыыыззз", "PERSON", "DAT", "Иван Ыыыззз"),
            ("Иван Петрова", "PERSON", "GEN", "Иван Петрова"),
            ("Alex Doe", "PERSON", "GEN", "Alex Doe"),
        ]
        items = [{"text": t, "kind": k, "case": c} for t, k, c, _ in examples]
        self.assertEqual(self.post("/inflect", {"items": items}),
                         (200, {"forms": [s for _, _, _, s in examples]}))

    def test_inflect_validation_and_no_error_echo(self):
        item = {"text": "Иван", "kind": "PERSON", "case": "DAT"}
        self.httpd.morph = Mock()
        for items in ([], [item] * 129, [None], [{**item, "text": "я" * 257}],
                      [{**item, "case": []}], [item, {**item, "case": "BAD"}],
                      [{**item, "kind": "ORG"}], [{**item, "kind": "EMAIL"}]):
            self.assertEqual(self.post("/inflect", {"items": items}), (400, {}))
        self.httpd.morph.parse.assert_not_called()
        self.httpd.morph.parse.side_effect = RuntimeError("synthetic-secret")
        with redirect_stderr(io.StringIO()) as errors:
            self.assertEqual(self.post("/inflect", {"items": [item]}), (503, {}))
        self.assertEqual(errors.getvalue(), "")

    def test_utf8_offsets_and_empty_fields(self):
        text = "👋 Оля из Москвы"
        self.httpd.model.map.return_value = [SimpleNamespace(text=text, spans=[
            SimpleNamespace(start=2, stop=5, type="PER"),
            SimpleNamespace(start=9, stop=15, type="LOC"),
        ])]
        status, result = self.request(["", text, " "])
        self.assertEqual(status, 200)
        self.assertEqual(result, {"entities": [[], [
            {"start": 5, "end": 11, "kind": "PERSON"},
            {"start": 17, "end": 29, "kind": "LOCATION"},
        ], []]})
        self.httpd.model.map.assert_called_once_with([text])

    def test_reject_invalid_or_oversized_input_before_inference(self):
        for texts in ([], [None], "not a list", [""] * (MAX_FIELDS + 1),
                      ["я" * (MAX_INPUT // 2 + 1)]):
            self.assertEqual(self.request(texts), (400, {}))
        self.httpd.model.map.assert_not_called()

    def test_no_partial_batch_or_error_echo(self):
        model = self.httpd.model
        model.map.return_value = []
        self.assertEqual(self.request(["sample"]), (503, {}))
        model.map.side_effect = RuntimeError("synthetic-secret")
        with redirect_stderr(io.StringIO()) as errors:
            self.assertEqual(self.request(["synthetic-secret"]), (503, {}))
        self.assertEqual(errors.getvalue(), "")


if __name__ == "__main__":
    unittest.main()
