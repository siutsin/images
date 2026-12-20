import unittest

import server

RAW = (b"From: a@example.com\r\nSubject: hi\r\nDate: Sun, 20 Dec 2026 10:00:00 +0000\r\n"
       b"Content-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\n"
       b"Content-Type: text/plain\r\n\r\nhello <b>world</b>\r\n--x\r\n"
       b"Content-Type: application/pdf; name=\"a.pdf\"\r\n"
       b"Content-Disposition: attachment; filename=\"a.pdf\"\r\n\r\nJVBERi0=\r\n--x--\r\n")
STRUCTURE = ('1 (UID 7 BODYSTRUCTURE (("TEXT" "PLAIN" NIL NIL NIL "7BIT" 20 2)'
             '("APPLICATION" "PDF" ("NAME" "a.pdf") NIL NIL "BASE64" 8)'
             ' "MIXED" ("BOUNDARY" "x")))').encode()


class FakeIMAP:
    commands = []

    def uid(self, command, *args):
        self.commands.append((command, args))
        if command == "search":
            return "OK", [b"7"]
        spec = args[-1]
        if "HEADER.FIELDS" in spec:
            return "OK", [(b"1 (UID 7 RFC822.SIZE 300 BODY[HEADER] {10}", RAW.split(b"\r\n\r\n")[0])]
        if "BODYSTRUCTURE" in spec:
            return "OK", [STRUCTURE]
        return "OK", [(b"1 (UID 7 BODY[]<0> {300}", RAW)]

    def logout(self):
        pass


class TestWrapper(unittest.TestCase):
    def setUp(self):
        FakeIMAP.commands = []
        server.connect = lambda: FakeIMAP()
        server._calls.clear()

    def test_search_and_read(self):
        result = server.call_tool("search", {"query": "hi"})
        self.assertFalse(result["isError"])
        self.assertIn("UNTRUSTED MAIL DATA", result["content"][0]["text"])
        msg_id = server.make_id("7")
        result = server.call_tool("get_message", {"id": msg_id})
        self.assertIn("hello <b>world</b>", result["content"][0]["text"])
        result = server.call_tool("get_attachment_metadata", {"id": msg_id})
        self.assertIn("a.pdf | application/pdf | 8 bytes", result["content"][0]["text"])
        sent = " ".join(str(c) for c in FakeIMAP.commands).upper()
        for banned in ("STORE", "EXPUNGE", "COPY", "MOVE", "APPEND", "DELETE", "RENAME", "CREATE"):
            self.assertNotIn(banned, sent)
        self.assertIn("BODY.PEEK", sent)

    def test_bad_id_and_unknown_tool(self):
        self.assertTrue(server.call_tool("get_message", {"id": "7.bad"})["isError"])
        self.assertTrue(server.call_tool("send", {})["isError"])
        self.assertEqual([t["name"] for t in server.TOOLS],
                         ["list_folders", "search", "get_message", "get_attachment_metadata"])


if __name__ == "__main__":
    unittest.main()
