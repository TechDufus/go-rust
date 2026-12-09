// bitflags' shape: items emitted by macros (nested two levels) inside
// `const _: () = { .. };` blocks are declared once, and an inherent `const fn`
// declared there wins over a same-named trait fn in const initializers.
mod nested_macros {
    #![allow(dead_code)]
    trait Tr {
        fn t(&self) -> u8;
    }

    macro_rules! declare_internal {
        ($name:ident) => {
            struct $name(u8);
            impl Tr for $name {
                fn t(&self) -> u8 {
                    self.0
                }
            }
        };
    }

    macro_rules! impl_public {
        ($pub_:ident) => {
            impl $pub_ {
                pub const fn retain(b: u8) -> Self {
                    $pub_(b)
                }
            }
        };
    }

    macro_rules! flags {
        (struct $P:ident; $($t:tt)*) => {
            struct $P(u8);
            const _: () = {
                declare_internal!(Internal);
                impl Default for $P {
                    fn default() -> Self {
                        $P(Internal(7).t())
                    }
                }
            };
            flags! { $($t)* }
        };
        (impl $P:ident; $($t:tt)*) => {
            impl $P {
                const A: Self = Self::retain(3);
            }
            const _: () = {
                impl_public!($P);
            };
            flags! { $($t)* }
        };
        () => {};
    }

    flags! {
        struct P;
        impl P;
    }

    pub fn run() {
        println!("{} {}", P::A.0, P::default().0);
    }
}

mod inherent_const_vs_trait {
    #![allow(dead_code)]
    trait Flags {
        fn from_bits_retain(b: u8) -> Self;
    }

    #[derive(Debug, Clone, Copy)]
    struct P(u8);

    impl Flags for P {
        fn from_bits_retain(b: u8) -> Self {
            P(b + 100)
        }
    }

    const _: () = {
        impl P {
            pub const fn from_bits_retain(b: u8) -> Self {
                P(b)
            }
        }
    };

    impl P {
        const A: Self = Self::from_bits_retain(1);
        const B: Self = P::from_bits_retain(2);
    }

    pub fn run() {
        println!("{:?} {:?} {:?}", P::A, P::B, <P as Flags>::from_bits_retain(3));
    }
}

fn main() {
    nested_macros::run();
    inherent_const_vs_trait::run();
}
