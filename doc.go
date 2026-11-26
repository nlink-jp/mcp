// Package mcp holds what every part of the nlink-jp MCP protocol layer shares:
// the protocol versions it speaks, the reserved _meta keys, the JSON-RPC error
// type and the error codes the specification allocates.
//
// The layer is dual-era (organization ADR-030): legacy revisions open with an
// initialize handshake (2025-11-25, 2025-06-18, 2024-11-05), the modern
// revision carries its version in each request's _meta (2026-07-28). The
// server side lives in package server, the client side in package client.
//
// The design this code follows is docs/en/design.md (source: docs/ja).
package mcp
