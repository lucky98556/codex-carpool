VERSION ?= 1.0.0
OUT ?= dist
PLUGIN = codex-carpool
ARTIFACT = $(PLUGIN)_$(VERSION)
PACKAGE_LIBRARY = $(PLUGIN)-v$(VERSION).so

.PHONY: test test-race build package clean

test:
	go test -count=1 ./...

test-race:
	go test -race -count=1 ./...

build:
	mkdir -p $(OUT)
	CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -ldflags "-s -w -X main.pluginVersion=$(VERSION)" -o $(OUT)/$(ARTIFACT).so ./cmd/$(PLUGIN)

package: build
	mkdir -p $(OUT)/package
	cp $(OUT)/$(ARTIFACT).so $(OUT)/package/$(PACKAGE_LIBRARY)
	cp README.md $(OUT)/package/README.md
	cp internal/quota/geoassets/LICENSE.ip2region.md $(OUT)/package/LICENSE.ip2region.md
	printf '%s\n' '$(VERSION)' > $(OUT)/package/VERSION
	# CPA 只接受根目录的插件 ID 或 ID-v版本库名；重建 ZIP，防止残留旧名称。
	rm -f $(OUT)/$(PLUGIN)_$(VERSION)_linux_amd64.zip
	cd $(OUT)/package && zip -9 ../$(PLUGIN)_$(VERSION)_linux_amd64.zip $(PACKAGE_LIBRARY) README.md VERSION LICENSE.ip2region.md
	# CPA 按附件文件名匹配校验记录，不能把 dist/ 等目录前缀写进去。
	cd $(OUT) && sha256sum $(ARTIFACT).so $(PLUGIN)_$(VERSION)_linux_amd64.zip > checksums.txt

clean:
	rm -rf $(OUT)
