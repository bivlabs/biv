import HelperCore
import Testing

@Test func everyWordExistsInBothLanguages() {
    #expect(Language.allCases.map(\.rawValue) == ["en", "ko"])
    for word in Word.allCases {
        let en = word.text(.en), ko = word.text(.ko)
        #expect(!en.isEmpty)
        #expect(!ko.isEmpty)
        #expect(en != ko)
    }
}

@Test func languageFollowsBivThenTheMac() {
    #expect(Language.choose(argument: .ko, preferred: ["en-US"]) == .ko)
    #expect(Language.choose(argument: .en, preferred: ["ko-KR"]) == .en)
    #expect(Language.choose(argument: nil, preferred: ["ko-KR", "en-US"]) == .ko)
    #expect(Language.choose(argument: nil, preferred: ["zh-Hans", "ko_KR"]) == .ko)
    #expect(Language.choose(argument: nil, preferred: ["en-US", "ko"]) == .en)
    #expect(Language.choose(argument: nil, preferred: ["fr-FR"]) == .en)
    #expect(Language.choose(argument: nil, preferred: []) == .en)
}
