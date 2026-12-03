#pragma once

#include <QJsonArray>
#include <QJsonDocument>
#include <QJsonObject>

namespace TestProviders {
inline QJsonObject terms(const QString &id = "notice-one") {
    return {{"id", id}, {"text", id == "notice-one" ? "Original notice" : "Updated notice"},
        {"links", QJsonArray{QJsonObject{{"label", "Terms"}, {"url", "https://example.test/terms"}}}}};
}

inline QJsonObject directory() {
    return QJsonDocument::fromJson(R"({"providers":[
        {"id":"claude","name":"Claude","enabled":true,"locked_by":null,"terms":null},
        {"id":"codex","name":"Codex","enabled":true,"locked_by":null,"terms":null},
        {"id":"cursor","name":"Cursor","enabled":true,"locked_by":null,"terms":null},
        {"id":"grok","name":"Grok","enabled":true,"locked_by":null,"terms":null},
        {"id":"opencodego","name":"OpenCodeGo","enabled":true,"locked_by":null,"terms":null},
        {"id":"musecode","name":"MuseCode","enabled":true,"locked_by":null,"terms":null},
        {"id":"antigravity","name":"Antigravity","enabled":false,"locked_by":null,
         "terms":{"id":"notice-one","text":"Original notice","links":[{"label":"Terms","url":"https://example.test/terms"}]}},
        {"id":"muse","name":"Muse","enabled":false,"locked_by":null,
         "terms":{"id":"notice-one","text":"Original notice","links":[{"label":"Terms","url":"https://example.test/terms"}]}}
    ]})").object();
}

inline QByteArray json(const QJsonObject &object) { return QJsonDocument(object).toJson(QJsonDocument::Compact); }

inline QByteArray changed(const QString &id, const QByteArray &body) {
    const auto request = QJsonDocument::fromJson(body).object();
    if (!request.value("enabled").isBool()) return {};
    for (const auto &value : directory().value("providers").toArray()) {
        auto entry = value.toObject();
        if (entry.value("id") != id) continue;
        entry["enabled"] = request.value("enabled");
        return json({{"provider", entry}, {"changed", true}, {"config_saved", "confirmed"}});
    }
    return {};
}
}
