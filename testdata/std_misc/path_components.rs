// Path::file_name / file_stem / extension / parent on Unix paths: trailing
// separators and "." components are ignored, ".." and root have no name,
// a leading dot does not start an extension.
use std::path::{Path, PathBuf};

fn show(s: &str) {
    let p = Path::new(s);
    println!(
        "{:?}: {:?} {:?} {:?} {:?}",
        s,
        p.file_name().and_then(|f| f.to_str()),
        p.file_stem().and_then(|f| f.to_str()),
        p.extension().and_then(|f| f.to_str()),
        p.parent().and_then(|f| f.to_str())
    );
}

fn main() {
    for s in [
        "/usr/bin/cargo",
        "a/b.tar.gz",
        "a/b/",
        "a/./",
        "foo",
        "/",
        "",
        ".bashrc",
        "x/..",
        ".",
        "/a",
        "./x.rs",
        "a//b.c",
    ] {
        show(s);
    }
    let pb = PathBuf::from("/tmp/out.log");
    println!("{:?}", pb.file_stem().and_then(|f| f.to_str()));
}
