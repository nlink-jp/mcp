# mcp is a library. `build` compiles every package; the probe command
# (cmd/mcpprobe, Phase 3) is the only binary, and it goes to dist/.

FUZZTIME ?= 3s

.PHONY: build test fuzz vet vuln clean

build:
	go build ./...
	go build -o dist/mcpprobe ./cmd/mcpprobe

# test runs the unit tests under the race detector, then each fuzz target for
# a short, bounded run (design §7).
test:
	go test -race ./...
	$(MAKE) fuzz

fuzz:
	go test -run '^$$' -fuzz '^FuzzReader$$' -fuzztime $(FUZZTIME) ./wire
	go test -run '^$$' -fuzz '^FuzzEndingReader$$' -fuzztime $(FUZZTIME) ./wire
	go test -run '^$$' -fuzz '^FuzzInspect$$' -fuzztime $(FUZZTIME) ./server
	go test -run '^$$' -fuzz '^FuzzEncodeValue$$' -fuzztime $(FUZZTIME) ./httpwire
	go test -run '^$$' -fuzz '^FuzzValidateMarks$$' -fuzztime $(FUZZTIME) ./httpwire

vet:
	go vet ./...

vuln:
	govulncheck ./...

clean:
	rm -rf dist
