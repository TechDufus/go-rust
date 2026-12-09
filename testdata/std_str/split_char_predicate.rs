// str::split / rsplit with char-predicate patterns: closures, char arrays
// and char slices (multi-byte chars included).
fn main() {
    let v = "1.2-3.4";
    let p: Vec<&str> = v.split(['.', '-']).collect();
    println!("{:?}", p);
    let q: Vec<&str> = "a1b22c".split(|c: char| c.is_ascii_digit()).collect();
    println!("{:?}", q);
    let r: Vec<String> = "x y,z".split(&[' ', ','][..]).map(|s| s.to_uppercase()).collect();
    println!("{:?}", r);
    let w: Vec<&str> = "héllo wörld".rsplit(|c| c == 'ö' || c == 'é').collect();
    println!("{:?} {}", w, "a-b".split(['-']).count());
}
