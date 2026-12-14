SHELL := /bin/bash
API_PORT ?= 8080
BASE_URL ?= http://127.0.0.1:$(API_PORT)
PYTHON ?= python3
API_IMAGE ?= go-url-shortener:local
export API_PORT API_IMAGE

.PHONY: up build test race smoke acceptance scan down

build:
	docker compose build api

up: build
	bash scripts/setup-local.sh
	@if [[ $${CACHE_ENABLED,,} == false ]]; then set -- api; fi; \
	docker compose up -d --no-build --wait --wait-timeout 90 "$$@"
	@echo "Open $(BASE_URL)"

test:
	docker build --target test --progress=plain .
	$(PYTHON) -m unittest discover -s tests -p 'test_*.py' -v

race:
	CGO_ENABLED=1 go test -count=1 -race ./...

smoke:
	@if [[ $${CACHE_ENABLED,,} == false && -z "$$SMOKE_ARGS" ]]; then set -- --expect-source postgres; fi; \
	$(PYTHON) scripts/smoke.py --base-url "$(BASE_URL)" "$$@" $(SMOKE_ARGS)

acceptance:
	$(PYTHON) tests/acceptance.py $(if $(IMAGE),--image "$(IMAGE)")

scan:
	@test -n "$(IMAGE)" || { echo 'Set IMAGE to the local image or registry digest' >&2; exit 2; }
	trivy image --exit-code 1 --severity HIGH,CRITICAL "$(IMAGE)"

down:
	docker compose --profile test-tools down
