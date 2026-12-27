plugins {
    id("com.android.application")
}

android {
    namespace = "com.example.app"
    compileSdk = 36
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
