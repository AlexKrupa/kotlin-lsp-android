plugins {
    id("com.android.library")
}

android {
    namespace = "com.example.withQa"
    compileSdk = 36
    defaultConfig {
        minSdk = 24
    }
    buildTypes {
        create("qa") {
            matchingFallbacks += "release"
        }
    }
}

dependencies {
    testImplementation(project(":testing"))
}
