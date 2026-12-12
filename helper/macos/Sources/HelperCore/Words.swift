public enum Language: String, CaseIterable, Sendable {
    case en, ko

    public static func choose(argument: Language?, preferred: [String]) -> Language {
        if let argument { return argument }
        for tag in preferred {
            let code = tag.split(whereSeparator: { $0 == "-" || $0 == "_" }).first.map { $0.lowercased() } ?? ""
            if let language = Language(rawValue: code) { return language }
        }
        return .en
    }
}

public enum Word: CaseIterable, Sendable {
    case using, idle, stop, banner, secureInput, notInFront

    public func text(_ language: Language) -> String {
        switch (self, language) {
        case (.using, .en): return "Biv is using this Mac"
        case (.using, .ko): return "Biv가 조작 중"
        case (.idle, .en): return "Biv is idle"
        case (.idle, .ko): return "Biv 대기 중"
        case (.stop, .en): return "Stop"
        case (.stop, .ko): return "멈추기"
        case (.banner, .en): return "Biv is using this Mac · Press Esc to stop"
        case (.banner, .ko): return "Biv가 이 컴퓨터를 쓰고 있어요 · Esc를 누르면 멈춰요"
        case (.secureInput, .en):
            return "Biv paused because secure keyboard entry is on, so Esc can't stop it. Finish the password field "
                + "or turn secure keyboard entry off. You can still use Stop in the menu bar."
        case (.secureInput, .ko):
            return "보안 키보드 입력이 켜진 상태에서는 Esc로 멈출 수 없어 Biv가 잠시 멈췄어요. 암호 입력을 마치거나 "
                + "보안 키보드 입력을 꺼 주세요. 메뉴 막대의 멈추기는 그대로 쓸 수 있어요."
        case (.notInFront, .en):
            return "Biv couldn't bring that app to the front, so it didn't act. Make sure the app has an open window "
                + "on this screen, then ask Biv again."
        case (.notInFront, .ko):
            return "Biv가 그 앱을 앞으로 가져오지 못해 조작하지 않았어요. 그 앱의 창이 이 화면에 열려 있는지 "
                + "확인한 뒤 다시 말씀해 주세요."
        }
    }
}
