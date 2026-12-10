// `x.into()` whose target is an unbound generic (`unpack<S, V: Store<S>>(x.into())`,
// ppv-lite86 / rand_chacha) uses the one `impl<W> From<X4<W>> for V512`.
#[derive(Clone, Copy, Debug)]
struct V128([u32; 4]);
#[derive(Clone, Copy, Debug)]
struct V512([V128; 4]);
#[derive(Clone, Copy, Debug)]
struct Lane(u32);
#[derive(Clone, Copy, Debug)]
struct X4<W>([W; 4]);

impl From<Lane> for V128 {
    fn from(l: Lane) -> Self { V128([l.0, l.0 + 1, l.0 + 2, l.0 + 3]) }
}
impl<W> From<X4<W>> for V512
where
    W: Copy,
    V128: From<W>,
{
    fn from(x: X4<W>) -> Self { V512([x.0[0].into(), x.0[1].into(), x.0[2].into(), x.0[3].into()]) }
}

fn take<S: Copy + std::fmt::Debug>(s: S) -> String { format!("{:?}", s) }

fn sum(v: V512) -> u32 { v.0.iter().map(|q| q.0.iter().sum::<u32>()).sum() }

trait Store<S> { fn unpack(s: S) -> Self; }
impl Store<V512> for X4<Lane> {
    fn unpack(s: V512) -> Self { X4([Lane(s.0[0].0[0]), Lane(s.0[1].0[1]), Lane(s.0[2].0[2]), Lane(s.0[3].0[3])]) }
}
fn unpack<S, V: Store<S>>(s: S) -> V { V::unpack(s) }

fn main() {
    let x = X4([Lane(1), Lane(10), Lane(100), Lane(1000)]);
    let v: V512 = x.into();
    println!("{:?}", v);
    println!("{}", sum(x.into()));
    println!("{}", take::<V512>(x.into()).len());
    let y: X4<Lane> = unpack(x.into());
    println!("{:?}", y);
}
