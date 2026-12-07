// Pinned test for HRTB closure return lifetime error (noncode) + valid look-alike.

fn take_hrtb(_: impl for<'a> FnOnce(&'a u32, &u32) -> &'a u32) {}

fn main() {
    take_hrtb(|a, b| b);
    take_hrtb(|a, _b| a);
}
