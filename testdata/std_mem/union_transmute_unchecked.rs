// zerocopy transmute_unchecked: a repr(C) generic union read through
// ManuallyDrop::into_inner, guarded by a block-local StaticAssert trait.
use std::marker::PhantomData;
use std::mem::ManuallyDrop;

macro_rules! static_assert {
    ($($tyvar:ident),* => $condition:expr) => {{
        trait StaticAssert {
            const ASSERT: bool;
        }
        impl<$($tyvar,)*> StaticAssert for ($(PhantomData<$tyvar>,)*) {
            const ASSERT: bool = {
                assert!($condition);
                $condition
            };
        }
        assert!(<($(PhantomData<$tyvar>,)*) as StaticAssert>::ASSERT);
    }};
}

unsafe fn transmute_unchecked<Src, Dst>(src: Src) -> Dst {
    static_assert!(Src, Dst => std::mem::size_of::<Src>() == std::mem::size_of::<Dst>());
    #[repr(C)]
    union Transmute<Src, Dst> {
        src: ManuallyDrop<Src>,
        dst: ManuallyDrop<Dst>,
    }
    unsafe { ManuallyDrop::into_inner(Transmute { src: ManuallyDrop::new(src) }.dst) }
}

trait Named {
    const NAME: &'static str;
}
impl<T> Named for (PhantomData<T>, u8) {
    const NAME: &'static str = "pair";
}

fn main() {
    let x: [u8; 4] = unsafe { transmute_unchecked(0x01020304u32.to_le()) };
    println!("{:?}", x);
    let f: u32 = unsafe { transmute_unchecked(1.5f32) };
    println!("{:#x}", f);
    println!("{}", <(PhantomData<i64>, u8) as Named>::NAME);
}
