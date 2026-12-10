// `x.parse().ok()` inside `and_then(..).unwrap_or(0)` takes its type from the
// later arithmetic in a wanted `Some(major * 10000 + ..)` (libc build.rs).
fn code(version: &str) -> Option<u64> {
    let mut pieces = version.trim().split(['.', '-']);
    let major = pieces.next().and_then(|x| x.parse().ok()).unwrap_or(0);
    let minor = pieces.next().and_then(|x| x.parse().ok()).unwrap_or(0);
    let patch = pieces.next().and_then(|x| x.parse().ok()).unwrap_or(0);
    Some(major * 10000 + minor * 100 + patch)
}

fn main() {
    println!("{:?} {:?} {:?}", code("3.1.56-git"), code("4"), code(" 9999999.0.1 "));
}
