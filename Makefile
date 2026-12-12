.PHONY: test test-backend test-fixtures check-frontend build-frontend build

test: test-backend test-fixtures check-frontend

test-backend:
	cd backend && MUSIC_REQUIRE_FIXTURE_SEED=1 go test ./...

test-fixtures:
	node fixtures/app/test/contract.mjs

check-frontend:
	cd frontend && npm run check

build-frontend:
	cd frontend && npm run build

build: build-frontend
	test -f frontend/build/200.html
	find backend/internal/web/dist -mindepth 1 -maxdepth 1 ! -name .gitkeep -exec rm -rf -- {} +
	cp -a frontend/build/. backend/internal/web/dist/
	cd backend && go build -o music ./cmd/music
