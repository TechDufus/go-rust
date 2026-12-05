//~ E0599
trait Shout {
    fn shout(&self) -> String;
}
impl Shout for str {
    fn shout(&self) -> String {
        self.to_uppercase()
    }
}

fn main() {
    let v = vec![1, 2, 3];
    v.frobnicate(); // E0599
    let s = String::from("a");
    let _ = s.shout(); // fine: user trait through String -> str
    let _ = s.len();
    5i32.not_a_method(); // E0599
    let o: Option<i32> = None;
    let _ = o.map(|x| x + 1);
    o.unwrap_never(); // E0599
}
