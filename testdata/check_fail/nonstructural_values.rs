//~ noncode:4
// Constants whose value is not structural-match used as patterns.
#[derive(PartialEq, Eq)]
struct Derived(u8);
struct NoDerive(u8);
impl PartialEq for NoDerive { fn eq(&self, _: &Self) -> bool { false } }
impl Eq for NoDerive {}
#[derive(PartialEq, Eq)]
struct Wrap(NoDerive);
#[derive(PartialEq, Eq)]
struct Param<T>(T);
const V: Vec<()> = Vec::new();
const N: NoDerive = NoDerive(0);
const W: Wrap = Wrap(NoDerive(0));
const P: Param<NoDerive> = Param(NoDerive(0));
const O: Option<NoDerive> = None;
const D: Derived = Derived(1);
const OD: Option<Derived> = None;
fn main() {
    if let V = Vec::new() {}
    match NoDerive(1) { N => {} _ => {} }
    match Wrap(NoDerive(1)) { W => {} _ => {} }
    match Param(NoDerive(1)) { P => {} _ => {} }
    match None { O => {} _ => {} }
    // fine: structural types
    match Derived(1) { D => {} _ => {} }
    match None::<Derived> { OD => {} _ => {} }
}
