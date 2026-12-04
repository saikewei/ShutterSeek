FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY fetch_models.py .
RUN python fetch_models.py
COPY --chmod=0644 engine.py server.py ./
COPY --chmod=0644 licenses/*.LICENSE ./licenses/
ENV FACE_MODEL_DIR=/app/weights PYTHONUNBUFFERED=1 OPENBLAS_NUM_THREADS=1 OMP_NUM_THREADS=2
USER 10003:10003
EXPOSE 8002
CMD ["python", "server.py"]
