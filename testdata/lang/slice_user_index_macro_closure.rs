// Macro-generated `impl Index<$name> for [T]` used inside a closure with a
// method-call index (`replace_with[mat.pattern()]`, aho-corasick).
use std::ops::Index;

#[derive(Clone, Copy, Debug)]
struct SmallIndex(u32);

impl SmallIndex {
    fn as_usize(&self) -> usize {
        self.0 as usize
    }
}

impl<T> Index<SmallIndex> for [T] {
    type Output = T;
    fn index(&self, i: SmallIndex) -> &T {
        &self[i.as_usize()]
    }
}

macro_rules! index_type_impls {
    ($name:ident) => {
        #[derive(Clone, Copy, Debug)]
        pub struct $name(SmallIndex);

        impl $name {
            fn as_usize(&self) -> usize {
                self.0.as_usize()
            }
        }

        impl<T> core::ops::Index<$name> for [T] {
            type Output = T;
            #[inline]
            fn index(&self, index: $name) -> &T {
                &self[index.as_usize()]
            }
        }
    };
}

index_type_impls!(PatternID);
index_type_impls!(StateID);

struct Match {
    pid: PatternID,
}

impl Match {
    fn pattern(&self) -> PatternID {
        self.pid
    }
}

fn with<F: FnMut(&Match) -> usize>(mut f: F) -> usize {
    f(&Match { pid: PatternID(SmallIndex(1)) }) + f(&Match { pid: PatternID(SmallIndex(2)) })
}

fn lens<B: AsRef<[u8]>>(reps: &[B]) -> usize {
    with(|mat| reps[mat.pattern()].as_ref().len())
}

fn main() {
    let reps = ["one", "two", "three"];
    println!("{}", lens(&reps));
    let s: &[&str] = &reps;
    println!("{} {} {}", s[PatternID(SmallIndex(2))], s[StateID(SmallIndex(0))], s[SmallIndex(1)]);
}
