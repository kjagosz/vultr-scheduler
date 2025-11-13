# syntax=docker/dockerfile:1
FROM golang:1.24.7-alpine AS build
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /app/vultr-scheduler

FROM alpine AS runtime
WORKDIR /app
COPY --from=build /app/vultr-scheduler /app/vultr-scheduler
ENV SCHEDULER_DB=/data/scheduler.db
RUN mkdir /data
EXPOSE 8080
HEALTHCHECK --interval=5m --timeout=3s \
  CMD curl -f http://localhost:8080/healthz || exit 1
CMD ["/app/vultr-scheduler"]