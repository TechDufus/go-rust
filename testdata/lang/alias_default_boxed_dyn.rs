// `Alias::default()` for a non-generic alias, boxed as a trait object
// (`Box<dyn DynDigest> = Box::new(sha2::Sha224::default())`): the value is
// the alias's own type, not a default of the wanted `dyn` type.
trait Size {
    fn size(&self) -> usize;
}
#[derive(Default)]
struct Wrap<T> {
    v: Vec<T>,
    tag: u8,
}
impl<T> Size for Wrap<T> {
    fn size(&self) -> usize {
        self.v.len() + self.tag as usize + std::mem::size_of::<T>()
    }
}
type Small = Wrap<u16>;
type Big = Wrap<u64>;

fn main() {
    let a: Box<dyn Size> = Box::new(Small::default());
    let b: Box<dyn Size> = Box::new(Big::default());
    println!("{} {}", a.size(), b.size());
}
