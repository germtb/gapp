# gapp-build

Single-source `build.rs` Prost integration for the [gapp](https://github.com/germtb/gapp) unified app framework.

Reads `gapp.json` (`sharedModels`, `externPaths`, `btreeMap`, `typeAttributes`, `fieldAttributes`) and compiles `.proto` files via `protox` + `prost-build` with zero `protoc` binary required.

```rust
// build.rs
fn main() {
    gapp_build::compile().unwrap();
}
```

For shared domain crates in a Cargo workspace:

```rust
// crates/protocol/build.rs
fn main() {
    gapp_build::compile_shared_models().unwrap();
}
```
