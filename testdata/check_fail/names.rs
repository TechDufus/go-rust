//~ E0425 E0405 E0433 E0432 E0422
use crate::missing::Thing; // E0432

struct Holder {
    v: Unknown, // E0425 (rustc 1.99 reports missing types as E0425)
}

impl NotATrait for Holder {} // E0405

fn main() {
    let a = undefined_value; // E0425
    let b = nowhere::f(); // E0433
    let c = Ghost { x: 1 }; // E0422
}
