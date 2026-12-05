// A Copy derive needs Clone (its own file: rustc reports it only when no
// derive fails earlier with E0204).
#[derive(Copy)]
struct F; // E0277: Copy without Clone

// fine: both derived
#[derive(Clone, Copy)]
struct G(u8);

fn main() {}
