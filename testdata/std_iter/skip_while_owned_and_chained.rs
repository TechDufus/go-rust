// Iterator::skip_while on owned and borrowed materialized iterators: the
// predicate runs only until it first fails, skipped owned items drop in
// order (clap_derive's doc-comment extraction chains it before flat_map).
struct D(&'static str);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn is_blank(s: &str) -> bool {
    s.trim().is_empty()
}

fn main() {
    let docs = vec![" ".to_string(), "".to_string(), "a\nb".to_string(), " ".to_string(), "c".to_string()];
    let lines: Vec<String> = docs
        .iter()
        .filter(|s| !s.is_empty())
        .map(|s| s.clone())
        .skip_while(|s| is_blank(s))
        .flat_map(|s| s.split('\n').map(|x| x.to_owned()).collect::<Vec<_>>())
        .collect();
    println!("{:?}", lines);
    let v = vec![1, 2, 5, 1, 7];
    let w: Vec<i32> = v.into_iter().skip_while(|x| *x < 3).collect();
    println!("{:?}", w);
    let ds = vec![D("x"), D("y"), D("z")];
    let kept: Vec<D> = ds.into_iter().skip_while(|d| d.0 != "y").collect();
    println!("kept {}", kept.len());
}
