// A user Index<PatternID> / IndexMut<PatternID> on Vec<T> and [T]
// (regex-automata primitives): reads and `&mut v[pid].1` through a field Vec,
// and slice / array bases.
#[derive(Clone, Copy, Debug)]
struct PatternID(u32);

impl<T> core::ops::Index<PatternID> for [T] {
    type Output = T;
    fn index(&self, index: PatternID) -> &T {
        &self[index.0 as usize]
    }
}

impl<T> core::ops::IndexMut<PatternID> for [T] {
    fn index_mut(&mut self, index: PatternID) -> &mut T {
        &mut self[index.0 as usize]
    }
}

impl<T> core::ops::Index<PatternID> for Vec<T> {
    type Output = T;
    fn index(&self, index: PatternID) -> &T {
        &self[index.0 as usize]
    }
}

impl<T> core::ops::IndexMut<PatternID> for Vec<T> {
    fn index_mut(&mut self, index: PatternID) -> &mut T {
        &mut self[index.0 as usize]
    }
}

struct Inner {
    slot_ranges: Vec<(usize, usize)>,
}

struct Info(Inner);

impl Info {
    fn slot(&self, pid: PatternID, g: usize) -> Option<usize> {
        let (start, _) = self.0.slot_ranges[pid];
        Some(start + g)
    }
    fn bump(&mut self, pid: PatternID) {
        let end = &mut self.0.slot_ranges[pid].1;
        *end += 10;
    }
}

fn main() {
    let mut info = Info(Inner { slot_ranges: vec![(0, 2), (2, 6)] });
    println!("{:?} {:?}", info.slot(PatternID(1), 1), info.slot(PatternID(0), 0));
    info.bump(PatternID(0));
    println!("{:?}", info.0.slot_ranges);
    let arr = [7u8, 8, 9];
    let sl: &[u8] = &arr;
    println!("{} {}", sl[PatternID(2)], arr[PatternID(0)]);
}
