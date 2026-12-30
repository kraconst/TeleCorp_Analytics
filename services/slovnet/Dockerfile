FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
ADD --checksum=sha256:f07270833d78523edc5781538d67038e95b43975e4a7ae757c693b687f9cbfca https://storage.yandexcloud.net/natasha-navec/packs/navec_news_v1_1B_250K_300d_100q.tar /app/nav.tar
ADD --checksum=sha256:16c3343a6572ddf0e2b2fc1923113de15a7f5ca5bde90e780dd590418665603e https://storage.yandexcloud.net/natasha-slovnet/packs/slovnet_ner_news_v1.tar /app/slov.tar
RUN chmod 444 nav.tar slov.tar
COPY server.py .
ENV OPENBLAS_NUM_THREADS=1 OMP_NUM_THREADS=1 SLOVNET_BIND=0.0.0.0
USER 65534:65534
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["python", "-c", "from urllib.request import urlopen; urlopen('http://127.0.0.1:8091/health', timeout=3).close()"]
CMD ["python", "-B", "server.py"]
