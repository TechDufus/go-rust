use utf_types::utf8::TwoByteSequence;

fn main() {
    println!("{} {} {}", TwoByteSequence::is(0xC3, 0xA9), TwoByteSequence::is(0xC0, 0x80), TwoByteSequence::is(0x41, 0x80));
}
