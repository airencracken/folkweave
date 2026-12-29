.PHONY: build image test test-js test-browser test-race test-mutation-anchors test-mutations test-container test-scale check demo

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$$(cat VERSION)" -o dist/folkweave ./cmd/folkweave

image: export GOOS=linux
image: build
	docker build -t folkweave:dev .

test-container: image
	python3 scripts/comfy.py container-lifecycle --image folkweave:dev --version development

test:
	go test ./...

test-js:
	node --test internal/folkweave/static/app.test.cjs

test-browser: build
	npm --prefix scripts/browser test

# Seeds 10,000 posts and 30,000 replies, then reports each reading page's time,
# statement count, and full scans. Slow, so it is not part of check.
test-scale:
	FOLKWEAVE_SCALE=1 go test -count=1 -run '^TestScale$$' -v ./internal/folkweave

# RACE_SHARD=I/N runs every Nth race test, starting at test I; CI spreads
# shards 0 to N-1 over parallel jobs.
RACE_SHARD ?= 0/1
test-race:
	GOWORK=off python3 scripts/comfy.py race --shard "$(RACE_SHARD)"

# Checks every mutation entry still fits the tree in about a second, without
# running tests. CI shards mutations/*.json, so this checks the same glob.
test-mutation-anchors:
	python3 scripts/comfy.py mutate --check mutations/*.json

test-mutations:
	python3 scripts/comfy.py mutate mutations/core.json mutations/previews.json mutations/album_cards.json mutations/audit.json mutations/polls.json mutations/clips.json mutations/share.json mutations/api_keys.json mutations/api_timeline.json mutations/join.json mutations/connect.json mutations/for_you.json mutations/search.json mutations/shared.json

check: test-mutation-anchors test-suite-assets test-config test-cli
	python3 scripts/comfy.py test-containers
	python3 scripts/release/test_config.py
	python3 scripts/test_project.py
	python3 scripts/test_mutation_shard.py
	go run ./tools/check-format
	go vet ./...
	$(MAKE) test test-js

demo: build
	./dist/folkweave demo

.PHONY: test-containers test-container-registry
test-containers:
	python3 scripts/comfy.py test-containers
test-container-registry:
	python3 scripts/comfy.py container-registry

.PHONY: test-cli
test-cli: build
	python3 "$$(go list -m -f '{{.Dir}}' github.com/airencracken/comfylib)/tools/check_password_cli.py" --binary dist/folkweave --command create-owner --data-env FOLKWEAVE_DATA_DIR --prompt "Password: " --confirmation "Confirm password: "
	python3 "$$(go list -m -f '{{.Dir}}' github.com/airencracken/comfylib)/tools/check_setup.py" --binary dist/folkweave --app folkweave

.PHONY: test-config
test-config:
	python3 scripts/comfy.py service-config

.PHONY: test-suite-assets
test-suite-assets: ## Verify shared module integration and deployment contracts
	python3 scripts/comfy.py check
	python3 scripts/comfy.py check-docs
	python3 scripts/comfy.py suite-deployment
	python3 scripts/comfy.py release-dispatch

.PHONY: release-preflight test-metrics-browser
release-preflight:
	python3 scripts/comfy.py release-plan --require-clean --cold-cache --output .release/plan.json

test-metrics-browser:
	python3 scripts/comfy.py metrics-browser
