# The image that runs an exporter on the kit. It runs /exporter/exporter.py, so mount the
# folder of your exporter at /exporter, or build an image with it:
#
#   FROM tapeshelf/exporter
#   COPY . /exporter/
#
# docs/exporters.md, "Running an exporter", shows it in docker-compose.
# Pinned by digest like the images of tapeshelf; docs/dependencies.md has it too.
FROM python:3.14-slim@sha256:f184ac0582d6fbb935f7398493e0e2dc0a378afb0ee0ce9fe9cf42529e419f76
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1 PYTHONPATH=/kit
COPY tapeshelf_exporter.py /kit/
WORKDIR /exporter
# An exporter needs no rights. A secret that it reads must be readable for this user.
USER 65534:65534
EXPOSE 8080
CMD ["python", "exporter.py"]
