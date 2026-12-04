"""Local detection and conservative grouping of face candidates."""
from collections import Counter
from pathlib import Path

import cv2
import faiss
import numpy as np

MODEL = "yunet-2023mar-sface-2021dec-1080-v1"
CLEAR_FACE_SIZE = 40
CLEAR_MATCH = .50
SMALL_MATCH = .60
SUPPORTED_REFERENCE_MATCH = .45
GROUP_MARGIN = .04
ROW = np.dtype([("id", "<i8"), ("photo", "<i8"), ("size", "<f4"), ("vector", "<f4", 128)])


class Detector:
    def __init__(self, directory: Path):
        cv2.setNumThreads(2)
        self.detect = cv2.FaceDetectorYN.create(str(directory / "detector.onnx"), "", (320, 320), .85, .3, 5000)
        self.recognize = cv2.FaceRecognizerSF.create(str(directory / "recognizer.onnx"), "")

    def __call__(self, image: bytes) -> list[dict]:
        im = cv2.imdecode(np.frombuffer(image, np.uint8), cv2.IMREAD_COLOR)
        if im is None:
            raise ValueError("invalid thumbnail")
        height, width = im.shape[:2]
        if max(height, width) > 2048:
            raise ValueError("oversized thumbnail")
        scale = min(1., 1080 / max(height, width))
        resized = cv2.resize(im, None, fx=scale, fy=scale, interpolation=cv2.INTER_AREA) if scale < 1. else im
        self.detect.setInputSize((resized.shape[1], resized.shape[0]))
        _, detected = self.detect.detect(resized)
        faces = []
        if detected is None:
            return faces
        for row in sorted(detected, key=lambda row: (row[1], row[0]))[:512]:
            row[:14] /= scale
            pixels = float(min(row[2], row[3]))
            x, y = np.clip(row[:2], 0, (width, height))
            right, bottom = np.clip(row[:2] + row[2:4], 0, (width, height))
            if right - x < 2 or bottom - y < 2:
                continue
            vector = self.recognize.feature(self.recognize.alignCrop(im, row)).reshape(-1)
            length = np.linalg.norm(vector)
            if not np.isfinite(length) or length <= 0:
                continue
            faces.append({
                "x": float(x / width), "y": float(y / height),
                "w": float((right - x) / width), "h": float((bottom - y) / height),
                "size": pixels, "score": float(row[14]), "vector": (vector / length).tolist(),
            })
        return faces


def groups(payload: bytes) -> list[dict]:
    rows = np.frombuffer(payload, dtype=ROW)
    if not len(rows):
        return []
    vectors = np.ascontiguousarray(rows["vector"])
    if not np.isfinite(vectors).all():
        raise ValueError("invalid embedding")
    faiss.omp_set_num_threads(2)
    index = faiss.IndexHNSWFlat(128, 16, faiss.METRIC_INNER_PRODUCT)
    index.hnsw.efConstruction = 80
    index.hnsw.efSearch = 48
    index.add(vectors)
    distances, neighbors = index.search(vectors, min(24, len(rows)))
    labels = np.full(len(rows), -1, dtype=np.int64)
    photos_per_group: dict[int, set[int]] = {}

    # Keep the reference check and require two clear members to support a borderline match.
    # Small faces still need a strong reference match and cannot support later assignments.
    for i in np.argsort(-rows["size"], kind="stable"):
        photo = int(rows["photo"][i])
        seed = rows["size"][i] >= CLEAR_FACE_SIZE
        threshold = CLEAR_MATCH if seed else SMALL_MATCH
        candidates: dict[int, float] = {}
        support: Counter[int] = Counter()
        supported: dict[int, float] = {}
        for similarity, j in zip(distances[i], neighbors[i]):
            if similarity < threshold:
                break
            label = labels[j] if j >= 0 else -1
            if label < 0 or rows["size"][j] < CLEAR_FACE_SIZE or photo in photos_per_group[label]:
                continue
            reference_similarity = float(np.dot(vectors[i], vectors[label]))
            if reference_similarity >= threshold:
                candidates[label] = reference_similarity
            elif seed and reference_similarity >= SUPPORTED_REFERENCE_MATCH:
                support[label] += 1
                if support[label] == 2:
                    supported[label] = reference_similarity
        candidates = candidates or supported
        ranked = sorted(candidates, key=candidates.get, reverse=True)
        if ranked and (len(ranked) == 1 or candidates[ranked[0]] - candidates[ranked[1]] >= GROUP_MARGIN):
            labels[i] = ranked[0]
            photos_per_group[ranked[0]].add(photo)
        elif seed:
            labels[i] = i
            photos_per_group[i] = {photo}

    return [{"face_id": int(rows["id"][i]), "group_id": int(rows["id"][label]),
             "score": float(np.clip(np.dot(vectors[i], vectors[label]), -1, 1))}
            for i, label in enumerate(labels) if label >= 0 and len(photos_per_group[label]) >= 2]
