// `<u8>::checked_add(*self, *v)` / `u16::wrapping_add(self, o)` inside a user
// trait impl for that primitive (num-traits) call the inherent method, not
// the impl's same-named one.
trait CheckedAdd: Sized {
    fn checked_add(&self, v: &Self) -> Option<Self>;
}

macro_rules! checked_impl {
    ($t:ty) => {
        impl CheckedAdd for $t {
            fn checked_add(&self, v: &$t) -> Option<$t> {
                <$t>::checked_add(*self, *v)
            }
        }
    };
}
checked_impl!(u8);
checked_impl!(i32);

trait Wrapping {
    fn wrapping_add(self, o: Self) -> Self;
}
impl Wrapping for u16 {
    fn wrapping_add(self, o: u16) -> u16 {
        u16::wrapping_add(self, o).wrapping_add(1)
    }
}

fn main() {
    println!("{:?} {:?}", 250u8.checked_add(10), CheckedAdd::checked_add(&200u8, &50));
    println!("{:?} {:?}", CheckedAdd::checked_add(&i32::MAX, &1), <i32 as CheckedAdd>::checked_add(&1, &2));
    println!("{}", Wrapping::wrapping_add(65535u16, 2));
}
