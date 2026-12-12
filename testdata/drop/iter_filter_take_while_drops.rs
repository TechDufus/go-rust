// filter drops each owned item it rejects as it rejects it; take_while
// drops the failing item and then the rest of its source.
struct D(&'static str);
impl Drop for D {
    fn drop(&mut self) {
        println!("drop {}", self.0);
    }
}

fn main() {
    let ds = vec![D("a"), D("bb"), D("c"), D("dd")];
    let kept: Vec<D> = ds.into_iter().filter(|d| d.0.len() == 2).collect();
    println!("kept {}", kept.len());
    let tw: Vec<D> = vec![D("x"), D("yy"), D("z")].into_iter().take_while(|d| d.0.len() == 1).collect();
    println!("took {}", tw.len());
}
