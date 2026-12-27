plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.app"
    compileSdk = 36
    dynamicFeatures += ":feature"
    defaultConfig {
        minSdk = 24
        resValue("string", "from.res.value", "value")
    }
    buildFeatures {
        resValues = true
    }
}

dependencies {
    implementation(project(":lib"))
}

androidComponents.onVariants { variant ->
    variant.sources.res?.addStaticSourceDirectory("extra/res")
    variant.androidTest?.sources?.res?.addStaticSourceDirectory("extraTest/res")
}
