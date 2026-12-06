// Constant and associated-constant evaluation cycles (E0391).
const SELF_CONST: usize = SELF_CONST;

const MUTUAL_A: u32 = MUTUAL_B;
const MUTUAL_B: u32 = MUTUAL_A;

const IMPL_REF: u32 = SImpl::C;
struct SImpl;
impl SImpl {
    const C: u32 = IMPL_REF;
}

trait TrAssoc {
    const C: u32;
}
const TRAIT_REF: u32 = <STrait>::C;
struct STrait;
impl TrAssoc for STrait {
    const C: u32 = TRAIT_REF;
}

// Valid look-alike: recursive generic associated const terminating at base case.
trait Nat {
    const VAL: usize;
}
struct Zero;
struct Succ<N>(N);
impl Nat for Zero {
    const VAL: usize = 0;
}
impl<N: Nat> Nat for Succ<N> {
    const VAL: usize = N::VAL + 1;
}
const THREE: usize = <Succ<Succ<Succ<Zero>>>>::VAL;

fn main() {}
