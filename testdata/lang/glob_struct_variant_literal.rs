// A struct-like enum variant brought in by a module-level glob import
// (`use Kind::*`) is built and matched by its bare name (allocator-api2's
// `AllocError { layout, non_exhaustive: () }`).
#[derive(Clone, PartialEq, Eq, Debug)]
pub enum Kind {
    CapacityOverflow,
    AllocError { size: usize, non_exhaustive: () },
}

use Kind::*;

struct Fail {
    kind: Kind,
}

fn fail(size: usize) -> Result<(), Fail> {
    if size > 8 {
        Err(Fail { kind: AllocError { size, non_exhaustive: () } })
    } else if size == 0 {
        Err(Fail { kind: CapacityOverflow })
    } else {
        Ok(())
    }
}

fn main() {
    for n in [3, 0, 12] {
        match fail(n) {
            Ok(()) => println!("ok"),
            Err(Fail { kind: AllocError { size, .. } }) => println!("alloc {}", size),
            Err(e) => println!("{:?}", e.kind),
        }
    }
    println!("{:?}", AllocError { size: 1, non_exhaustive: () });
}
