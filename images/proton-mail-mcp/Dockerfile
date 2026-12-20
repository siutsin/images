FROM python:3.14-slim-bookworm@sha256:4d84f2ac464feeb211ba2fdc3e8766446938404b01ab71b16171404119d20b85

WORKDIR /app
COPY server.py .
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["python3", "/app/server.py"]
