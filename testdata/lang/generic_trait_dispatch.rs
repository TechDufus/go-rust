// `gen::<f64>()` through `where Standard: Distribution<T>` picks the
// Distribution<f64> impl; `rng.gen()` on `rng: &mut R` with `&mut self`
// takes Self = R, not `&mut R` (a blanket impl covers both).
// A trait's provided method reached through a blanket impl has its own
// generics (`gen_range<T, R>` under `impl<R: Core> Rng for R`); an
// argument typed only by a generic trait bound (`R: SampleRange<T>`)
// takes the self type of the matching impl, and T follows back from it;
// `Self` is a value in a unit struct's trait impl.
mod shadowed {
    trait Core {
        fn next(&mut self) -> u32;
    }

    trait SampleRange<T> {
        fn sample<G: Core + ?Sized>(self, g: &mut G) -> T;
    }

    impl SampleRange<u32> for std::ops::Range<u32> {
        fn sample<G: Core + ?Sized>(self, g: &mut G) -> u32 {
            self.start + g.next() % (self.end - self.start)
        }
    }

    trait Rng: Core {
        fn gen_range<T, R: SampleRange<T>>(&mut self, range: R) -> T {
            range.sample(self)
        }
    }

    impl<R: Core + ?Sized> Rng for R {}

    struct Lcg(u32);
    impl Core for Lcg {
        fn next(&mut self) -> u32 {
            self.0 = self.0.wrapping_mul(1103515245).wrapping_add(12345);
            self.0 >> 8
        }
    }

    pub fn run() {
        let mut r = Lcg(7);
        let a: Vec<u32> = (0..5).map(|_| r.gen_range(10..20)).collect();
        println!("{:?}", a);
    }
}

mod two_impls {
    trait Core {
        fn next(&mut self) -> u32;
    }

    trait SampleRange<T> {
        fn sample<G: Core + ?Sized>(self, g: &mut G) -> T;
    }

    impl<T: Copy + std::ops::Add<Output = T> + std::ops::Rem<Output = T> + std::ops::Sub<Output = T> + From<u8> + TryFrom<u32>> SampleRange<T> for std::ops::Range<T> where <T as TryFrom<u32>>::Error: std::fmt::Debug {
        fn sample<G: Core + ?Sized>(self, g: &mut G) -> T {
            self.start + T::try_from(g.next() % 1000).unwrap() % (self.end - self.start)
        }
    }

    trait Rng: Core {
        fn gen_range<T, R: SampleRange<T>>(&mut self, range: R) -> T {
            range.sample(self)
        }
    }

    impl<R: Core + ?Sized> Rng for R {}

    impl<T: Copy + PartialEq + From<u8>> SampleRange<T> for std::ops::RangeInclusive<T> {
        fn sample<G: Core + ?Sized>(self, _g: &mut G) -> T {
            let e = *self.end();
            let (a, b) = self.clone().into_inner();
            if e == b && *self.start() == a { b } else { a }
        }
    }

    struct Lcg(u32);
    impl Core for Lcg {
        fn next(&mut self) -> u32 {
            self.0 = self.0.wrapping_mul(1103515245).wrapping_add(12345);
            self.0 >> 8
        }
    }

    pub fn run() {
        let mut r = Lcg(7);
        let a: Vec<u32> = (0..5).map(|_| r.gen_range(10..20)).collect();
        println!("{:?} {} {}", a, r.gen_range(3u8..=9), r.gen_range(1u64..4));
    }
}

mod unit_self {
    trait Machine: Copy {
        type V;
        unsafe fn instance() -> Self;
        fn name(self) -> &'static str;
    }

    #[derive(Copy, Clone)]
    struct Generic;
    impl Machine for Generic {
        type V = u32;
        unsafe fn instance() -> Self {
            Self
        }
        fn name(self) -> &'static str {
            "generic"
        }
    }

    #[derive(Copy, Clone)]
    struct Pair(u8);
    impl Machine for Pair {
        type V = u8;
        unsafe fn instance() -> Self {
            Self(3)
        }
        fn name(self) -> &'static str {
            "pair"
        }
    }

    fn drive<M: Machine>() -> &'static str {
        let m = unsafe { M::instance() };
        m.name()
    }

    pub fn run() {
        println!("{} {}", drive::<Generic>(), drive::<Pair>());
        let g = unsafe { Generic::instance() };
        println!("{}", g.name());
    }
}

mod want_picks_impl {
    trait RngCore {
        fn next_u32(&mut self) -> u32;
    }

    impl<R: RngCore + ?Sized> RngCore for &mut R {
        fn next_u32(&mut self) -> u32 {
            (**self).next_u32()
        }
    }

    struct Standard;

    trait Distribution<T> {
        fn sample<R: Rng + ?Sized>(&self, rng: &mut R) -> T;
    }

    trait Rng: RngCore {
        fn gen<T>(&mut self) -> T
        where
            Standard: Distribution<T>,
        {
            Standard.sample(self)
        }
    }

    impl<R: RngCore + ?Sized> Rng for R {}

    impl Distribution<u32> for Standard {
        fn sample<R: Rng + ?Sized>(&self, rng: &mut R) -> u32 {
            rng.next_u32()
        }
    }

    impl Distribution<f64> for Standard {
        fn sample<R: Rng + ?Sized>(&self, rng: &mut R) -> f64 {
            let v: u32 = rng.gen();
            v as f64 / 4294967296.0
        }
    }

    struct Lcg(u32);
    impl RngCore for Lcg {
        fn next_u32(&mut self) -> u32 {
            self.0 = self.0.wrapping_mul(1103515245).wrapping_add(12345);
            self.0
        }
    }

    pub fn run() {
        let mut x = Lcg(7);
        let a: u32 = x.gen();
        let f: f64 = x.gen();
        let r = &mut x;
        let b: u32 = r.gen();
        println!("{} {:.6} {}", a, f, b);
    }
}

fn main() {
    shadowed::run();
    two_impls::run();
    unit_self::run();
    want_picks_impl::run();
}
