// main returning Err: `Error: {e:?}` on stderr and exit status 1.
fn main() -> Result<(), String> {
    println!("a");
    Err("bad".to_string())
}
