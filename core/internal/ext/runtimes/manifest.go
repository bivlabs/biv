package runtimes

type platform struct{ name, os, arch string }

type release struct {
	version, url, digest, member string
}

const (
	bunBase    = "https://github.com/oven-sh/bun/releases/download/bun-v1.3.10/"
	uvBase     = "https://github.com/astral-sh/uv/releases/download/0.10.4/"
	pythonBase = "https://github.com/astral-sh/python-build-standalone/releases/download/20261201/"
)

var pins = map[platform]release{
	{"bun", "darwin", "arm64"}: {
		"1.3.10", bunBase + "bun-darwin-aarch64.zip",
		"82034e87c9d9b4398ea619aee2eed5d2a68c8157e9a6ae2d1052d84d533ccd8d", "bun-darwin-aarch64/bun",
	},
	{"bun", "darwin", "amd64"}: {
		"1.3.10", bunBase + "bun-darwin-x64-baseline.zip",
		"f9686c4e4e760db4cde77a0f1fad05e552648b9c9cbfa4f7fc9a7ec26b9f3267", "bun-darwin-x64-baseline/bun",
	},
	{"uv", "darwin", "arm64"}: {
		"0.10.4", uvBase + "uv-aarch64-apple-darwin.tar.gz",
		"a6852e4dc565c8fedcf5adcdf09fca7caf5347739bed512bd95b15dada36db51", "uv-aarch64-apple-darwin/uv",
	},
	{"uv", "darwin", "amd64"}: {
		"0.10.4", uvBase + "uv-x86_64-apple-darwin.tar.gz",
		"df6dd1c3ebeab4369a098c516c15c233c62bf789a40a4864b30dad1d38d7604e", "uv-x86_64-apple-darwin/uv",
	},
}

type folderRelease struct {
	release
	memberDigest string
	size         int64
	firstRun     []string
}

var pythonFirstRun = []string{"-I", "-c", "import ssl, sqlite3, ctypes"}

var folderPins = map[platform]folderRelease{
	{"python", "darwin", "arm64"}: {release{
		"3.13.18", pythonBase + "cpython-3.13.18+20261201-aarch64-apple-darwin-install_only_stripped.tar.gz",
		"268742d897c489ab565f7d6d00079ddf27cf5960abae4901dfb9abe51a774474", "python/bin/python3.13",
	}, "d0a1d09729f94e133f3432e3b4d64ab562e149735c7c07a95ba5b0aa4ca9fb76", 25542879, pythonFirstRun},
	{"python", "darwin", "amd64"}: {release{
		"3.13.18", pythonBase + "cpython-3.13.18+20261201-x86_64-apple-darwin-install_only_stripped.tar.gz",
		"da5273ffab2c8ea9dcade58c3f9fbf9df8cc43c7838b7d1e65b0a00b8c2e4e06", "python/bin/python3.13",
	}, "f4b68f51de3859f393d4d4453204753cd7af32efc9eee151bda32336507de10a", 25287203, pythonFirstRun},
}
