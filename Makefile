.PHONY: proto-lint proto-gen backend-vet backend-test backend-integration compose-dev-up compose-dev-down mobile-test mobile-release

proto-lint:
	cd proto && buf lint

proto-gen:
	cd proto && buf generate

backend-vet:
	cd backend && go vet ./pkg/... ./services/...

backend-test:
	cd backend && go test -race -cover ./pkg/... ./services/...

backend-integration:
	cd backend && go test -tags=integration -race -v ./tests/integration/...

backend-security:
	cd backend && go test -tags=security -v ./tests/security/...

compose-dev-up:
	docker compose -f infra/docker-compose.yml -f infra/docker-compose.dev.yml up -d --build

compose-dev-down:
	docker compose -f infra/docker-compose.yml -f infra/docker-compose.dev.yml down -v

mobile-test:
	cd mobile && ./gradlew :shared:jvmTest :shared:verifySqlDelightMigration

mobile-release:
	cd mobile && ./gradlew :androidApp:assembleRelease :androidApp:bundleRelease
