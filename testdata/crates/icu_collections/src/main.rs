use icu_collections::codepointinvlist::CodePointInversionListBuilder;

fn main() {
    let mut b = CodePointInversionListBuilder::new();
    b.add_range('A'..='Z');
    b.add_char('_');
    b.add_range('a'..='z');
    b.remove_char('Q');
    let s = b.build();
    println!("{} {} {} {}", s.contains('A'), s.contains('Q'), s.contains('_'), s.contains('1'));
    println!("size={}", s.size());
    let ranges: Vec<_> = s.iter_ranges().collect();
    println!("{:?}", ranges);
}
