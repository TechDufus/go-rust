// str::split_once / rsplit_once with char, &str and &String patterns,
// multi-byte separators, and no match.
fn main() {
    let s = "key=value=more";
    println!("{:?} {:?}", s.split_once('='), s.rsplit_once('='));
    println!("{:?} {:?}", s.split_once("=v"), s.split_once("zz"));
    let owned = String::from("héllo wörld");
    let sep = String::from("ö");
    println!("{:?} {:?}", owned.split_once(' '), owned.split_once(&sep));
    println!("{:?}", owned.rsplit_once('l'));
    if let Some((a, b)) = "a:b".split_once(':') {
        println!("{}|{}", a, b);
    }
}
