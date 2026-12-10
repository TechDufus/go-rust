// Traits declared inside a fn body (zerocopy static_assert! StaticAssert) with
// blanket impls over PhantomData tuples, read as `<T as Trait>::CONST`.
use std::marker::PhantomData;

fn sized<A, B>() -> bool {
    trait Check {
        const OK: bool;
    }
    impl<A, B> Check for (PhantomData<A>, PhantomData<B>) {
        const OK: bool = std::mem::size_of::<A>() == std::mem::size_of::<B>();
    }
    <(PhantomData<A>, PhantomData<B>) as Check>::OK
}

fn main() {
    trait Named {
        const NAME: &'static str;
    }
    impl Named for u8 {
        const NAME: &'static str = "byte";
    }
    println!("{}", <u8 as Named>::NAME);
    println!("{} {}", sized::<u32, [u8; 4]>(), sized::<u32, u64>());
}
