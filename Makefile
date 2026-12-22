.PHONY: build build-go build-swift bundle dmg release sha test bump publish clean

VERSION      := $(shell cat VERSION)
XCODE_PROJECT := menubar/menubar/menubar.xcodeproj
SCHEME       := menubar
APP_BUILD_DIR := build/app
APP          := $(APP_BUILD_DIR)/Framelog.app
DMG          := build/Framelog-$(VERSION).dmg

build: build-go build-swift

build-go:
	cd core && go build \
		-ldflags "-X main.Version=$(VERSION)" \
		-o framelogd \
		./cmd/framelogd

build-swift:
	xcodebuild \
		-project $(XCODE_PROJECT) \
		-scheme $(SCHEME) \
		-configuration Release \
		MARKETING_VERSION=$(VERSION) \
		CURRENT_PROJECT_VERSION=$(VERSION) \
		PRODUCT_NAME=Framelog \
		CONFIGURATION_BUILD_DIR=$(PWD)/$(APP_BUILD_DIR) \
		$(XCODE_EXTRA_FLAGS) \
		build \
		| grep -E "error:|Build succeeded|BUILD FAILED" || true

# Copy framelogd into the app bundle so "Install Core" can find it.
bundle: build
	@# build-swift pipes xcodebuild through grep, which hides a failed
	@# Swift build — refuse to bundle an app with no executable (0.18.0
	@# shipped a DMG that held only framelogd this way).
	@test -x $(APP)/Contents/MacOS/Framelog || \
		{ echo "error: Swift build failed: $(APP)/Contents/MacOS/Framelog is missing"; exit 1; }
	cp core/framelogd $(APP)/Contents/MacOS/framelogd

# Wrap the bundled app in a DMG for distribution.
dmg: bundle
	mkdir -p build/staging
	cp -R $(APP) build/staging/
	ln -sf /Applications build/staging/Applications
	hdiutil create \
		-volname "Framelog $(VERSION)" \
		-srcfolder build/staging \
		-ov -format UDZO \
		$(DMG)
	rm -rf build/staging
	@echo "Created $(DMG)"

# Full release artifact: Go + Swift + bundle + DMG.
release: dmg sha

# Print the sha256 of the DMG for pasting into the Homebrew cask formula.
sha:
	@shasum -a 256 $(DMG)

test:
	cd core && go test ./... -race
	xcodebuild \
		-project $(XCODE_PROJECT) \
		-scheme $(SCHEME) \
		-destination 'platform=macOS' \
		test \
		| grep -E "PASS|FAIL|error:" || true

bump:
	@set -e; \
	test "$$(git branch --show-current)" = main || { echo "error: run make bump from main"; exit 1; }; \
	git pull --ff-only; \
	read -p "New version (current: $$(cat VERSION)): " v; \
	echo "$$v" > VERSION; \
	git add VERSION; \
	git commit -m "Bump version to $$v"; \
	git tag "v$$v"; \
	git push origin main; \
	git push origin "v$$v"; \
	echo "Tagged and pushed v$$v — release CI is running."

# Publish the newest version tag from this Mac instead of waiting for GitHub.
# DRY_RUN=1 tests and builds without publishing. Keeps the Mac awake.
publish:
	@caffeinate -i scripts/publish.sh

clean:
	rm -rf core/framelogd build/
