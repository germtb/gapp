use std::path::PathBuf;

fn main() {
    let proto_dir = PathBuf::from("../proto");
    let proto_file = proto_dir.join("app.proto");
    println!("cargo:rerun-if-changed={}", proto_file.display());
    let fds = protox::compile([&proto_file], [&proto_dir]).expect("protox compile failed");
    prost_build::Config::new()
        .compile_fds(fds)
        .expect("prost_build compile_fds failed");
}
