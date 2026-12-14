FROM python:3.12-slim AS weights
WORKDIR /download
COPY deploy/gliner/model.json deploy/gliner/download_model.py ./
RUN python download_model.py

FROM python:3.12-slim AS runtime
WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    HF_HUB_OFFLINE=1 \
    TOKENIZERS_PARALLELISM=false
RUN pip install --no-cache-dir --only-binary=:all: \
    onnxruntime==1.24.3 tokenizers==0.23.3 numpy==2.4.2

FROM runtime
ENV DETECTOR_MODEL=distilbert
COPY --from=weights /download/checkpoint /opt/distilbert
COPY deploy/gliner/server.py deploy/gliner/distilbert.py deploy/gliner/context_rules.py deploy/gliner/transcript_rules.py /app/
USER 10001:10001
EXPOSE 8090
CMD ["python", "/app/server.py"]
