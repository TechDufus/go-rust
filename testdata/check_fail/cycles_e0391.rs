// 1. Supertrait cycles (direct, mutual, and via `where Self:`).
trait SuperDirect: SuperDirect {}

trait SuperA: SuperB {}
trait SuperB: SuperA {}

trait SuperWhere
where
    Self: SuperWhereB,
{
}
trait SuperWhereB: SuperWhere {}

// 2. Implied-bounds cycle via associated-type bounds.
trait HasT {
    type T;
}
trait ImpliedCycle: HasT<T: ImpliedCycle> {}

// Valid look-alike: non-cyclic associated-type bound.
trait Leaf {}
trait ImpliedOk: HasT<T: Leaf> {}

// 3. Trait default type-parameter cycles.
trait DefaultSelf<X = Box<dyn DefaultSelf>> {}

trait DefaultMutA<X = Box<dyn DefaultMutB>> {}
trait DefaultMutB<Y = Box<dyn DefaultMutA>> {}

// Valid look-alike: explicit type argument breaks the cycle.
trait DefaultOk<X = Box<dyn DefaultOk<u32>>> {}

// 4. Supertrait associated-type self-reference cycles.
trait Sub {
    type Input;
}
trait Proc: Sub<Input = Self::Input> {
    type Input;
}

trait IterSelf: Iterator<Item = Self::Item> {}

trait FooItem {
    type Item;
}
trait BarItem<T> {
    type Item;
}
trait BazItem: FooItem + BarItem<Self::Item> {}

// Valid look-alikes: BarNoItem does not define Item, or qualified projection.
trait BarNoItem<T> {}
trait BazOk1: FooItem + BarNoItem<Self::Item> {}
trait BazOk2: FooItem + BarItem<<Self as FooItem>::Item> {}

// 5. Generic parameter bound / where-clause associated-type cycles.
trait Pair {
    type A;
    type B;
}
fn bad_bound_assoc<T: Pair<A = T::B>>() {}
fn bad_where_assoc<T>()
where
    T: Pair<A = T::B>,
{
}

// Valid look-alikes: B comes from another trait, or qualified projection.
trait OtherB {
    type B;
}
trait OnlyA {
    type A;
}
fn ok_bound_other<T: OtherB + OnlyA<A = T::B>>() {}
fn ok_bound_qself<T: Pair<A = <T as Pair>::B>>() {}

// 6. Enum discriminant struct-literal cycle.
#[repr(u8)]
enum Alpha {
    V1 = 41,
    V2 = Self::V1 as u8 + 1,
    V3 = Self::V1 {} as u8 + 2,
}

fn main() {}
