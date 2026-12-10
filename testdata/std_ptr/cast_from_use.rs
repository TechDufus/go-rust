// `p.cast()` with no turbofish takes its target from the use: `ptr::read(p.cast())`
// / `ptr::write(p.cast(), word)` read and write a u64 group word over a byte
// array (hashbrown's generic SWAR Group), and the match masks agree with rustc.
use core::num::NonZeroU64;
use core::ptr;

#[derive(Copy, Clone, PartialEq, Eq, Debug)]
#[repr(transparent)]
struct Tag(u8);
impl Tag {
    const EMPTY: Tag = Tag(0b1111_1111);
    const DELETED: Tag = Tag(0b1000_0000);
}

type GroupWord = u64;
const BITMASK_STRIDE: usize = 8;
const BITMASK_MASK: GroupWord = u64::from_ne_bytes([Tag::DELETED.0; 8]) as GroupWord;

fn repeat(tag: Tag) -> GroupWord {
    GroupWord::from_ne_bytes([tag.0; Group::WIDTH])
}

#[derive(Copy, Clone)]
struct Group(GroupWord);

impl Group {
    const WIDTH: usize = size_of::<Self>();
    unsafe fn load(ptr: *const Tag) -> Self {
        unsafe { Group(ptr::read_unaligned(ptr.cast())) }
    }
    fn match_tag(self, tag: Tag) -> BitMask {
        let cmp = self.0 ^ repeat(tag);
        BitMask((cmp.wrapping_sub(repeat(Tag(0x01))) & !cmp & repeat(Tag::DELETED)).to_le())
    }
    fn match_empty(self) -> BitMask {
        BitMask((self.0 & (self.0 << 1) & repeat(Tag::DELETED)).to_le())
    }
    fn match_full(self) -> BitMask {
        BitMask((self.0 & repeat(Tag::DELETED)).to_le() ^ BITMASK_MASK)
    }
}

#[derive(Copy, Clone)]
struct BitMask(GroupWord);
impl BitMask {
    fn remove_lowest_bit(self) -> Self {
        BitMask(self.0 & (self.0 - 1))
    }
    fn lowest_set_bit(self) -> Option<usize> {
        if let Some(nonzero) = NonZeroU64::new(self.0) {
            Some(nonzero.trailing_zeros() as usize / BITMASK_STRIDE)
        } else {
            None
        }
    }
    fn any_bit_set(self) -> bool {
        self.0 != 0
    }
}
impl IntoIterator for BitMask {
    type Item = usize;
    type IntoIter = BitMaskIter;
    fn into_iter(self) -> BitMaskIter {
        BitMaskIter(BitMask(self.0 & !0))
    }
}
struct BitMaskIter(BitMask);
impl Iterator for BitMaskIter {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        let bit = self.0.lowest_set_bit()?;
        self.0 = self.0.remove_lowest_bit();
        Some(bit)
    }
}

fn main() {
    println!("{} {:x}", Group::WIDTH, BITMASK_MASK);
    let tags = [Tag(5), Tag::EMPTY, Tag(5), Tag(0x17), Tag::DELETED, Tag::EMPTY, Tag(5), Tag(0x7f), Tag::EMPTY];
    let g = unsafe { Group::load(tags.as_ptr()) };
    println!("{:016x} {:016x}", g.0, repeat(Tag(5)));
    let m: Vec<usize> = g.match_tag(Tag(5)).into_iter().collect();
    let e: Vec<usize> = g.match_empty().into_iter().collect();
    let f: Vec<usize> = g.match_full().into_iter().collect();
    println!("{:?} {:?} {:?} {}", m, e, f, g.match_tag(Tag(0x33)).any_bit_set());
    let g2 = unsafe { Group::load(tags.as_ptr().add(1)) };
    println!("{:?}", g2.match_empty().into_iter().collect::<Vec<_>>());
}
