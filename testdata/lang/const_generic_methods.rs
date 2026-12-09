// Const generics as tinystr's `concat::<M, Q>(self, other: TinyAsciiStr<M>) ->
// TinyAsciiStr<Q>` uses them: M from the argument's type, Q from the wanted
// result (an annotation, or a later `Subtag::from_tiny(result)` argument use),
// and `Tiny { bytes: [..; 3] }` literals taking N from their array field.

mod concat {
    #![allow(dead_code)]
    #[derive(Debug, Clone, Copy, PartialEq)]
    struct Tiny<const N: usize> {
        bytes: [u8; N],
    }

    impl<const N: usize> Tiny<N> {
        const fn len(&self) -> usize {
            let mut i = 0;
            while i < N && self.bytes[i] != 0 {
                i += 1;
            }
            i
        }
        const fn resize<const M: usize>(self) -> Tiny<M> {
            let mut out = [0u8; M];
            let mut i = 0;
            while i < M && i < N {
                out[i] = self.bytes[i];
                i += 1;
            }
            Tiny { bytes: out }
        }
        const fn concat<const M: usize, const Q: usize>(self, other: Tiny<M>) -> Tiny<Q> {
            let mut result = self.resize::<Q>();
            let mut i = self.len();
            let mut j = 0;
            while i < Q && j < M {
                result.bytes[i] = other.bytes[j];
                i += 1;
                j += 1;
            }
            result
        }
    }

    struct Subtag(Tiny<8>);
    impl Subtag {
        const fn from_tiny(t: Tiny<8>) -> Self {
            Subtag(t)
        }
    }

    fn into_subtag(a: Tiny<3>, b: Tiny<4>) -> Subtag {
        let result = a.concat(b);
        Subtag::from_tiny(result)
    }

    pub fn run() {
        let a = Tiny { bytes: [b'u', b's', 0] };
        let b = Tiny { bytes: [b'c', b'a', 0, 0] };
        println!("{:?}", into_subtag(a, b).0.bytes);
        let c: Tiny<3> = a.concat(b);
        println!("{:?}", c.bytes);
    }
}

mod literal {
    #![allow(dead_code)]
    #[derive(Debug, Clone, Copy)]
    struct Tiny<const N: usize> {
        bytes: [u8; N],
    }

    impl<const N: usize> Tiny<N> {
        fn cap(&self) -> usize {
            N
        }
    }

    pub fn run() {
        let a = Tiny { bytes: [b'u', b's', 0] };
        println!("{} {:?}", a.cap(), a.bytes);
        let b: Tiny<2> = Tiny { bytes: [1, 2] };
        println!("{}", b.cap());
    }
}

fn main() {
    concat::run();
    literal::run();
}
