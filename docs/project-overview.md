# Project Overview

CBZOptimizer is a Go CLI that optimizes comic archives (`.cbz`, `.cbr`) and PDF files by converting page images to modern formats (currently WebP).

## High-level flow

1. Load chapters from archive files, or extract PDF pages as images (`internal/pdf`: `pdfimages` for full-page scans, `pdftoppm` rendering otherwise).
2. Decode pages and optionally split oversized pages.
3. Convert images with the selected converter.
4. Write optimized output as CBZ.

## Main components

- `cmd/cbzoptimizer`: CLI commands and flag wiring (`optimize`, `watch`).
- `internal/cbz`: archive loading (including PDF page extraction) and writing.
- `internal/pdf`: PDF page extraction (embedded scans via `pdfimages`, rendering via `pdftoppm`).
- `internal/manga`: chapter and page domain models.
- `internal/utils`: orchestration utilities (`optimize` flow and file helpers).
- `pkg/converter`: converter abstraction and format implementations.

## Watch mode

`watch` monitors a directory tree for archive/PDF file changes and runs optimization automatically. By default it only reacts to changes going forward; pass `--backfill` to also optimize archives that already exist in the folder at startup.

## Key runtime requirements

- Go 1.25+
- `pdftoppm`, `pdfimages`, `pdfinfo` (poppler-utils) for PDF input.
- WebP encoder setup via `cmd/encoder-setup` for WebP conversion tests and runtime support.
