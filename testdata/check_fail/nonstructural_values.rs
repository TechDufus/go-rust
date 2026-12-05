//~ noncode:8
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
// a type with no PartialEq at all is judged by type, whatever the value
struct Bare;
const NB: Option<Bare> = None;
const RB: Result<u8, Bare> = Ok(1);
const TB: (Option<Bare>, u8) = (None, 1);
const PB: Option<Param<Bare>> = None;
const EB: &[NoDerive] = &[];
fn main() {
    if let V = Vec::new() {}
    match NoDerive(1) { N => {} _ => {} }
    match Wrap(NoDerive(1)) { W => {} _ => {} }
    match Param(NoDerive(1)) { P => {} _ => {} }
    match None { O => {} _ => {} }
    // fine: structural types
    match Derived(1) { D => {} _ => {} }
    match None::<Derived> { OD => {} _ => {} }
    match None::<Bare> { NB => {} _ => {} }
    match Ok::<u8, Bare>(1) { RB => {} _ => {} }
    match (None::<Bare>, 1u8) { TB => {} _ => {} }
    match None::<Param<Bare>> { PB => {} _ => {} }
    // fine: a hand-written PartialEq covers parts the value does not build
    match &[NoDerive(1)] as &[NoDerive] { EB => {} _ => {} }
}
