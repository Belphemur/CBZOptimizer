# Development Guide

## Build

```bash
go build -o cbzconverter ./cmd/cbzoptimizer
```

## Encoder setup (required for WebP conversion)

```bash
go build -tags encoder_setup -o encoder-setup ./cmd/encoder-setup
./encoder-setup
```

## Test

```bash
go test ./...
```

## Lint

```bash
golangci-lint run
```

## Important behavior

- Input supports CBZ, CBR and PDF (PDF needs `pdftoppm` from poppler-utils; PDF tests skip when it is missing).
- Output is always CBZ.
- `--override` replaces source CBZ files and removes source CBR/PDF files after successful conversion.
- Full-page scanned PDF pages keep their embedded JPEG/PNG; other pages are rendered to PNG at `--pdf-dpi` (default 150). Pages then go through the normal conversion pipeline.
- Watch mode performs recursive directory monitoring.
