"""Fetch and verify the two redistributable OpenCV Zoo models."""
from hashlib import sha256
from pathlib import Path
from time import sleep
from urllib.error import URLError
from urllib.request import urlopen

MODELS = (
    ("face_detection_yunet", "face_detection_yunet_2023mar.onnx",
     "detector.onnx", "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4"),
    ("face_recognition_sface", "face_recognition_sface_2021dec.onnx",
     "recognizer.onnx", "0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79"),
)

def download(url: str, limit: int) -> bytes:
    for attempt in range(3):
        try:
            with urlopen(url, timeout=60) as response:
                data = response.read(limit + 1)
            if len(data) > limit:
                raise ValueError("Download size limit exceeded")
            return data
        except (URLError, OSError):
            if attempt == 2:
                raise
            sleep(2 ** attempt)
    raise RuntimeError("No download attempt completed")


if __name__ == "__main__":
    target = Path("weights")
    target.mkdir(exist_ok=True)
    for directory, filename, name, digest in MODELS:
        route = f"opencv/opencv_zoo/main/models/{directory}"
        model = download(f"https://media.githubusercontent.com/media/{route}/{filename}", 45 * 1024 * 1024)
        if sha256(model).hexdigest() != digest:
            raise SystemExit(f"Checksum mismatch for {name}")
        (target / name).write_bytes(model)
