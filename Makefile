.PHONY: all dev build test lint fmt helm-template helm-lint \
	docker-build docker-build-api docker-build-web docker-push \
	docker-compose-up docker-compose-down k8s-run k8s-stop \
	lint-web format-check-web

GO_PACKAGE=./cmd/gateway
IMAGE_REGISTRY?=000000000000.dkr.ecr.eu-central-1.amazonaws.com
IMAGE_PATH?=tools/admin-gateway
API_IMAGE=$(IMAGE_REGISTRY)/$(IMAGE_PATH)/api
WEB_IMAGE=$(IMAGE_REGISTRY)/$(IMAGE_PATH)/web
TAG?=latest
GIT_SHA?=$(shell git rev-parse --short=12 HEAD 2>/dev/null)
EXTRA_TAG?=
# By default push both :latest and git sha (if available).
IMAGE_TAGS?=$(TAG) $(if $(EXTRA_TAG),$(EXTRA_TAG),$(GIT_SHA))
IMAGE_TAGS:=$(strip $(sort $(IMAGE_TAGS)))
COMPOSE_FILES=-f docker-compose.yaml -f docker-compose.dev.yaml

all: build

build: backend web-build

backend:
	go build -o bin/gateway $(GO_PACKAGE)

backend-deps:
	go mod download

backend-run:
	go run $(GO_PACKAGE)

web-build:
	cd web && npm install && npm run build

web-run:
	cd web && npm run dev

dev:
	docker compose $(COMPOSE_FILES) up --build

lint:
	@if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run ./...; \
	else \
		echo "golangci-lint not installed, skipping Go lint checks"; \
	fi
	cd web && npm run lint

lint-web:
	cd web && npm run lint

format-check-web:
	cd web && npm run format:check

test:
	go test ./...
	cd web && npm run test

fmt:
	go fmt ./...

helm-template:
	helm template gateway ./.deploy/helm

helm-lint:
	helm lint ./.deploy/helm -f ./.deploy/helm/values.yaml

docker-build: docker-build-api docker-build-web

docker-build-api:
	@for tag in $(IMAGE_TAGS); do \
	  docker build --platform linux/arm64 -f Dockerfile -t $(API_IMAGE):$$tag .; \
	done

docker-build-web:
	@for tag in $(IMAGE_TAGS); do \
	  docker build --platform linux/arm64 -f web/Dockerfile -t $(WEB_IMAGE):$$tag ./web; \
	done

docker-push:
	@for tag in $(IMAGE_TAGS); do \
	  docker push $(API_IMAGE):$$tag; \
	  docker push $(WEB_IMAGE):$$tag; \
	done

docker-compose-up:
	docker compose up --build

docker-compose-down:
	docker compose down

k8s-run:
	helm upgrade --install admin-gateway ./.deploy/helm --namespace admin-gateway --create-namespace

k8s-stop:
	kubectl delete namespace admin-gateway --ignore-not-found=true
