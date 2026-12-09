// A user trait method named like a primitive's inherent method (idna's
// `PunycodeCodeUnit::is_ascii` for char): the inherent method wins on a concrete
// receiver, behind references too, while a receiver typed by a bounded type
// parameter (`T: Unit`, directly or as `&T` in a closure) uses the trait's.
// `<u8 as Unit>::is_ascii(&1)` types its literal from Self.

mod refs_and_generics {
    #![allow(dead_code)]
    trait Unit {
        fn is_ascii(&self) -> bool;
        fn is_delimiter(&self) -> bool;
    }

    impl Unit for char {
        fn is_ascii(&self) -> bool {
            true
        }
        fn is_delimiter(&self) -> bool {
            *self == '-'
        }
    }

    impl Unit for u8 {
        fn is_ascii(&self) -> bool {
            false
        }
        fn is_delimiter(&self) -> bool {
            *self == b'-'
        }
    }

    fn plain(label: &[char]) -> bool {
        for c in label.iter() {
            if !c.is_ascii() {
                return false;
            }
        }
        true
    }

    fn generic<T: Unit>(xs: &[T]) -> Vec<bool> {
        xs.iter().map(|x| x.is_ascii()).collect()
    }

    pub fn run() {
        println!("{} {}", plain(&['b', 'ü']), plain(&['a']));
        let b = 200u8;
        let rb = &b;
        println!("{} {} {}", b.is_ascii(), rb.is_ascii(), 'é'.is_ascii());
        println!("{} {}", 'x'.is_delimiter(), b'-'.is_delimiter());
        println!("{:?} {:?}", generic(&['é']), generic(&[1u8]));
        println!("{} {}", Unit::is_ascii(&'é'), <u8 as Unit>::is_ascii(&1));
    }
}

mod bound_receivers {
    #![allow(dead_code)]
    trait Unit {
        fn is_ascii(&self) -> bool;
    }
    impl Unit for char {
        fn is_ascii(&self) -> bool {
            true
        }
    }
    fn direct<T: Unit>(x: &T) -> bool {
        x.is_ascii()
    }
    fn by_val<T: Unit>(x: T) -> bool {
        x.is_ascii()
    }
    pub fn run() {
        println!("{} {}", direct(&'é'), by_val('é'));
    }
}

fn main() {
    refs_and_generics::run();
    bound_receivers::run();
}
