use url::Url;

fn main() {
    let u = Url::parse("https://user:pass@example.com:8443/a/b/c?foo=bar&x=1#frag").unwrap();
    println!("scheme={}", u.scheme());
    println!("username={}", u.username());
    println!("password={:?}", u.password());
    println!("host={:?}", u.host_str());
    println!("port={:?}", u.port());
    println!("path={}", u.path());
    println!("query={:?}", u.query());
    println!("fragment={:?}", u.fragment());
    let joined = u.join("../d?k=v").unwrap();
    println!("joined={}", joined.as_str());
}
