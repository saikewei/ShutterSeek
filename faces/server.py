"""Private worker API. Only the application connects to this network."""
import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import logging
import os
from pathlib import Path
from threading import Lock
from time import monotonic

from engine import MODEL, ROW, Detector, groups

logging.basicConfig(level=logging.INFO, format="%(asctime)s %(message)s")
log = logging.getLogger("faces")
MAX_PHOTO = 12 * 1024 * 1024
MAX_CLUSTER = ROW.itemsize * 250_000
slot = Lock()


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def reply(self, status: int, body: dict):
        raw = json.dumps(body, separators=(",", ":"), allow_nan=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        if self.path == "/healthz":
            self.reply(200, {"model": MODEL})
        else:
            self.reply(404, {"error": "not found"})

    def do_POST(self):
        if self.path not in ("/detect", "/cluster"):
            self.reply(404, {"error": "not found"})
            return
        limit = MAX_PHOTO if self.path == "/detect" else MAX_CLUSTER
        try:
            size = int(self.headers.get("Content-Length", "-1"))
        except ValueError:
            size = -1
        if not 0 <= size <= limit:
            self.reply(413, {"error": "invalid input size"})
            return
        if not slot.acquire(blocking=False):
            self.reply(503, {"error": "worker busy"})
            return
        start = monotonic()
        try:
            self.connection.settimeout(15)
            payload = self.rfile.read(size)
            if len(payload) != size:
                raise ValueError("incomplete body")
            result = self.server.detector(payload) if self.path == "/detect" else groups(payload)
            log.info("event=%s_finished count=%d seconds=%.2f", self.path[1:], len(result), monotonic()-start)
            self.reply(200, {"model": MODEL, "items": result})
        except (BrokenPipeError, ConnectionResetError, TimeoutError):
            log.info("event=request_disconnected")
        except Exception as err:
            log.warning("event=inference_error type=%s", type(err).__name__)
            self.reply(422, {"error": "inference failed"})
        finally:
            slot.release()


if __name__ == "__main__":
    server = ThreadingHTTPServer((os.getenv("FACE_BIND", "0.0.0.0"), int(os.getenv("FACE_PORT", "8002"))), Handler)
    server.detector = Detector(Path(os.getenv("FACE_MODEL_DIR", "weights")))
    log.info("event=faces_ready model=%s", MODEL)
    server.serve_forever()
