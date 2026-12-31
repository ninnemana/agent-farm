CONTROLLER_GEN ?= go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.18.0
ENVTEST ?= go run sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.3

.PHONY: build test test-e2e manifests manifests-rbac generate proto lint envtest-assets docker-build deploy ui

ui:
	npm --prefix ui run build
	rm -rf internal/controlplane/web/dist
	cp -R ui/apps/web/dist internal/controlplane/web/dist

build:
	go build ./...

test:
	go test ./...

test-e2e:
	@test -d test/e2e || { echo "test/e2e is Phase 6"; exit 1; }
	go test -tags=e2e ./test/e2e/...

manifests:
	$(CONTROLLER_GEN) crd paths="./api/..." output:crd:artifacts:config=config/crd/bases

manifests-rbac:
	$(CONTROLLER_GEN) rbac:roleName=manager-role paths="./internal/..." output:rbac:artifacts:config=config/rbac
	$(CONTROLLER_GEN) webhook paths="./internal/..." output:webhook:artifacts:config=config/webhook

generate:
	$(CONTROLLER_GEN) object paths="./api/..."

proto:
	@test -f proto/buf.yaml || { echo "proto is Phase 4/6"; exit 1; }
	buf generate

lint:
	golangci-lint run

envtest-assets:
	$(ENVTEST) use

docker-build:
	@test -f Dockerfile || { echo "Dockerfile is Phase 2"; exit 1; }
	docker build -t kennel-operator:latest .

deploy:
	kubectl apply -k config/default
