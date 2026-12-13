package main

// 纯 Go 实现的 SQLite 驱动（无需 CGO），可以静态编译到 x64 / arm64，在 Alpine 上直接运行。
import _ "modernc.org/sqlite"
